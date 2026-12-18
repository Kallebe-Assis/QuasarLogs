// Package api expõe a API REST (/api/v1) e serve a interface React embutida.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Kallebe-Assis/QuasarLogs/internal/cfgbackup"
	"github.com/Kallebe-Assis/QuasarLogs/internal/config"
	"github.com/Kallebe-Assis/QuasarLogs/internal/ingest"
	"github.com/Kallebe-Assis/QuasarLogs/internal/license"
	"github.com/Kallebe-Assis/QuasarLogs/internal/maint"
	"github.com/Kallebe-Assis/QuasarLogs/internal/nat"
	"github.com/Kallebe-Assis/QuasarLogs/internal/settings"
	"github.com/Kallebe-Assis/QuasarLogs/internal/store"
	"github.com/Kallebe-Assis/QuasarLogs/internal/system"
	"github.com/Kallebe-Assis/QuasarLogs/internal/update"
)

const sessionCookie = "ql_session"
const sessionTTL = 12 * time.Hour

type Server struct {
	Cfg      config.Config
	Pool     *pgxpool.Pool
	Store    *store.Store
	Settings *settings.Manager
	Ingest   *ingest.Ingester
	Maint    *maint.Worker
	Nat      *nat.Aggregator
	Sys      *system.System
	Update   *update.Checker
	License  *license.Manager // licença da Central NQ (nil = desligada)
	Backup   *cfgbackup.Runner // backup de configuração para a Central NQ
	Web      fs.FS            // conteúdo de web/dist (pode ser nil no desenvolvimento)

	loginMu   sync.Mutex
	loginFail map[string][]time.Time
	setupMu   sync.Mutex // impede dois "primeiro administrador" ao mesmo tempo
	nonceMu   sync.Mutex
	nonces    map[string]time.Time
	pullMu    sync.Mutex    // uma importação do NetQuasar por vez
	syncPages syncTracker   // lotes recebidos de cada devices.sync paginado
	exportSem chan struct{} // limita exportações simultâneas (cada uma segura uma conexão do banco por minutos)
}

type ctxKey int

const userKey ctxKey = 1

func userFrom(r *http.Request) *store.User {
	u, _ := r.Context().Value(userKey).(*store.User)
	return u
}

func (s *Server) Router() http.Handler {
	s.loginFail = map[string][]time.Time{}
	s.nonces = map[string]time.Time{}
	s.exportSem = make(chan struct{}, 2)

	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(securityHeaders)

	r.Route("/api/v1", func(r chi.Router) {
		r.Use(middleware.NoCache)
		r.Use(s.licenseGate)
		r.Get("/license/status", s.licenseStatus)
		r.Get("/health", s.health)
		r.Get("/setup/status", s.setupStatus)
		// rotas sem sessão chamadas pela interface: também exigem o cabeçalho (um site de fora não consegue
		// mandar formulário que faça login, logout ou confirme rede/porta no navegador de quem está logado)
		r.Group(func(r chi.Router) {
			r.Use(requireCSRFHeader)
			r.Post("/license/refresh", s.licenseRefresh)
			r.Post("/setup", s.setup)
			r.Post("/auth/login", s.login)
			r.Post("/auth/logout", s.logout)
			r.Post("/network/confirm", s.networkConfirm)
			r.Post("/port/confirm", s.portConfirm)
		})

		// webhook do NetQuasar (autenticado por assinatura HMAC, sem sessão)
		r.Post("/integrations/netquasar/devices", s.netquasarDevices)
		r.Post("/integrations/netquasar/ping", s.netquasarPing)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)
			r.Get("/auth/me", s.me)
			r.Put("/auth/password", s.changeOwnPassword)
			r.Get("/dashboard", s.dashboard)
			r.Get("/dashboard/volume", s.dashboardVolume)
			r.Get("/logs", s.logs)
			r.Get("/logs/export", s.logsExport)
			r.Get("/devices", s.listDevices)
			r.Get("/devices/unknown", s.listUnknown)
			r.Get("/meta", s.meta)
			r.Get("/nat", s.natSearch)
			r.Get("/nat/export", s.natExport)
			r.Get("/nat/status", s.natStatus)

			r.Group(func(r chi.Router) {
				r.Use(requireAdmin)
				r.Post("/devices", s.createDevice)
				r.Put("/devices/{id}", s.updateDevice)
				r.Delete("/devices/{id}", s.deleteDevice)
				r.Post("/devices/unknown/approve", s.approveUnknown)
				r.Post("/devices/unknown/dismiss", s.dismissUnknown)

				r.Get("/settings", s.getSettings)
				r.Put("/settings/general", s.putGeneral)
				r.Put("/settings/syslog", s.putSyslog)
				r.Put("/settings/retention", s.putRetention)
				r.Put("/settings/netquasar", s.putNetQuasar)
				r.Put("/settings/nat", s.putNat)
				r.Post("/settings/netquasar/secret", s.rotateSecret)
				r.Get("/settings/netquasar/deliveries", s.webhookDeliveries)
				r.Post("/settings/netquasar/pull", s.netquasarPullNow)
				r.Get("/settings/config-backup", s.configBackupStatus)
				r.Post("/settings/config-backup/send", s.configBackupSend)
				r.Get("/settings/config-export", s.configExport)
				r.Post("/settings/config-import", s.configImport)

				r.Get("/system", s.systemInfo)
				r.Post("/system/rsyslog/apply", s.rsyslogApply)
				r.Post("/system/rsyslog/restart", s.rsyslogRestart)
				r.Post("/system/maintenance", s.runMaintenance)
				r.Get("/system/audit", s.audit)
				r.Get("/system/update", s.updateState)
				r.Post("/system/update/check", s.updateCheck)
				r.Post("/system/update/apply", s.updateApply)

				r.Get("/network", s.networkGet)
				r.Post("/network/apply", s.networkApply)
				r.Get("/port", s.portGet)
				r.Post("/port/apply", s.portApply)

				r.Get("/users", s.listUsers)
				r.Post("/users", s.createUser)
				r.Put("/users/{id}", s.updateUser)
				r.Put("/users/{id}/password", s.resetUserPassword)
				r.Delete("/users/{id}", s.deleteUser)
			})
		})
		r.NotFound(func(w http.ResponseWriter, r *http.Request) { writeErr(w, 404, "rota não encontrada") })
	})

	r.NotFound(s.spa)
	return r
}

// spa serve os arquivos da interface; qualquer rota desconhecida devolve o index.html.
func (s *Server) spa(w http.ResponseWriter, r *http.Request) {
	if s.Web == nil {
		http.Error(w, "interface não embutida neste build (rode npm run build em web/)", 404)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p != "" {
		if f, err := s.Web.Open(p); err == nil {
			st, _ := f.Stat()
			f.Close()
			if st != nil && !st.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				http.FileServer(http.FS(s.Web)).ServeHTTP(w, r)
				return
			}
		}
	}
	b, err := fs.ReadFile(s.Web, "index.html")
	if err != nil {
		http.Error(w, "index.html ausente", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(b)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// ---------------- autenticação ----------------

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil || c.Value == "" {
			writeErr(w, 401, "faça login")
			return
		}
		u, err := s.Store.UserBySession(r.Context(), c.Value)
		if err != nil {
			writeErr(w, 401, "sessão expirada, faça login de novo")
			return
		}
		// proteção CSRF: alterações exigem o cabeçalho que só o nosso front envia
		if r.Method != http.MethodGet && r.Header.Get("X-QL-Request") != "1" {
			writeErr(w, 403, "requisição recusada")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	})
}

func requireCSRFHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-QL-Request") != "1" {
			writeErr(w, 403, "requisição recusada")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u := userFrom(r); u == nil || u.Role != "admin" {
			writeErr(w, 403, "apenas administradores")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) clientIP(r *http.Request) string {
	if s.Cfg.TrustProxy {
		// X-Real-IP é definido pelo proxy (o cliente não controla); no X-Forwarded-For só vale
		// o último item, que é o que o nosso proxy acrescentou — os anteriores o cliente pode forjar.
		if xr := strings.TrimSpace(r.Header.Get("X-Real-IP")); xr != "" && net.ParseIP(xr) != nil {
			return xr
		}
		if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
			parts := strings.Split(xf, ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(last) != nil {
				return last
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return s.Cfg.TrustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	list, err := s.Store.ListAudit(r.Context(), 300, q.Get("q"), q.Get("grupo"))
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) record(r *http.Request, action string, detail map[string]any) {
	u := userFrom(r)
	var id *int
	name := ""
	if u != nil {
		id, name = &u.ID, u.Username
	}
	s.Store.Audit(context.Background(), id, name, action, detail, s.clientIP(r))
}

// ---------------- utilitários ----------------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func serverErr(w http.ResponseWriter, err error) {
	log.Printf("erro: %v", err)
	writeErr(w, 500, "erro interno: "+err.Error())
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 5<<20))
	if err := dec.Decode(v); err != nil {
		return errors.New("JSON inválido: " + err.Error())
	}
	return nil
}

func storeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, 404, "não encontrado")
	case errors.Is(err, store.ErrDuplicate):
		writeErr(w, 409, "já existe um registro com esse valor")
	default:
		serverErr(w, err)
	}
}
