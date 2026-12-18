package api

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// licenseGate: com a licença bloqueada (Central NQ), a API só responde o que a tela de bloqueio precisa.
// O webhook do NetQuasar também é recusado. A coleta de syslog continua (ingest não passa por aqui).
func (s *Server) licenseGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.License == nil || licenseAlwaysOpen(r.URL.Path) || s.License.Allowed() {
			next.ServeHTTP(w, r)
			return
		}
		st := s.License.Status()
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "license_blocked", "reason": st.Reason})
	})
}

func licenseAlwaysOpen(p string) bool {
	p = strings.TrimSuffix(p, "/")
	switch p {
	case "/api/v1/health", "/api/v1/license/status", "/api/v1/license/refresh", "/api/v1/setup/status", "/api/v1/port/confirm", "/api/v1/network/confirm":
		return true
	}
	return false
}

func (s *Server) licenseStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.License.Status())
}

// licenseRefresh força um check-in agora (botão «Verificar novamente» da tela de bloqueio).
func (s *Server) licenseRefresh(w http.ResponseWriter, r *http.Request) {
	// sem login: no máximo uma consulta à Central a cada 20 s (senão qualquer um faria o servidor martelar a Central)
	if s.License != nil && s.License.SinceLastCheck() >= 20*time.Second {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 25*time.Second)
		s.License.CheckNow(ctx)
		cancel()
	}
	writeJSON(w, 200, s.License.Status())
}
