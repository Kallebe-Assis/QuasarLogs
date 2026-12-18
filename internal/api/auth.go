package api

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo"
	"github.com/Kallebe-Assis/QuasarLogs/internal/store"
)

var usernameRe = regexp.MustCompile(`^[a-zA-Z0-9._@-]{3,64}$`)

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	dbOK := s.Pool.Ping(r.Context()) == nil
	code := 200
	if !dbOK {
		code = 503
	}
	writeJSON(w, code, map[string]any{"ok": dbOK, "version": buildinfo.Version, "commit": buildinfo.Commit, "database": dbOK})
}

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := s.Store.CountUsers(r.Context())
	if err != nil {
		serverErr(w, err)
		return
	}
	g := s.Settings.Get().General
	writeJSON(w, 200, map[string]any{"needs_setup": n == 0, "system_name": g.SystemName, "version": buildinfo.Version})
}

// setup cria o primeiro administrador; só funciona enquanto não houver nenhum usuário.
func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username, Name, Password string
		SystemName               string `json:"system_name"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	n, err := s.Store.CountUsers(r.Context())
	if err != nil {
		serverErr(w, err)
		return
	}
	if n > 0 {
		writeErr(w, 409, "o sistema já foi configurado")
		return
	}
	if msg := validateNewUser(in.Username, in.Name, in.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	u, err := s.Store.CreateUser(r.Context(), in.Username, in.Name, in.Password, "admin")
	if err != nil {
		storeErr(w, err)
		return
	}
	if sn := strings.TrimSpace(in.SystemName); sn != "" {
		g := s.Settings.Get().General
		g.SystemName = sn
		s.Settings.Save(r.Context(), "general", g)
	}
	s.Store.Audit(r.Context(), &u.ID, u.Username, "setup.primeiro_admin", nil, s.clientIP(r))
	if !s.startSession(w, r, u) {
		return
	}
	writeJSON(w, 201, u)
}

func validateNewUser(username, name, password string) string {
	if !usernameRe.MatchString(strings.TrimSpace(username)) {
		return "usuário deve ter de 3 a 64 caracteres (letras, números, . _ @ -)"
	}
	if strings.TrimSpace(name) == "" {
		return "informe o nome"
	}
	return validatePassword(password)
}

func validatePassword(p string) string {
	if len(p) < 8 {
		return "a senha precisa de pelo menos 8 caracteres"
	}
	if len(p) > 72 {
		return "a senha pode ter no máximo 72 caracteres"
	}
	return ""
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u *store.User) bool {
	tok, err := s.Store.CreateSession(r.Context(), u.ID, sessionTTL, s.clientIP(r), r.UserAgent())
	if err != nil {
		serverErr(w, err)
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: s.isHTTPS(r), MaxAge: int(sessionTTL.Seconds()),
	})
	return true
}

// tooManyAttempts limita a 10 tentativas erradas por IP a cada 15 minutos.
func (s *Server) tooManyAttempts(ip string, failed bool) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	cut := time.Now().Add(-15 * time.Minute)
	list := s.loginFail[ip][:0]
	for _, t := range s.loginFail[ip] {
		if t.After(cut) {
			list = append(list, t)
		}
	}
	if failed {
		list = append(list, time.Now())
	}
	if len(list) == 0 {
		delete(s.loginFail, ip)
	} else {
		s.loginFail[ip] = list
	}
	// limpeza geral de IPs antigos para o mapa não crescer sem limite
	if len(s.loginFail) > 1000 {
		for k, v := range s.loginFail {
			if len(v) == 0 || v[len(v)-1].Before(cut) {
				delete(s.loginFail, k)
			}
		}
	}
	return len(list) >= 10
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ip := s.clientIP(r)
	if s.tooManyAttempts(ip, false) {
		writeErr(w, 429, "muitas tentativas; aguarde 15 minutos")
		return
	}
	u, err := s.Store.UserByUsername(r.Context(), strings.TrimSpace(in.Username))
	if err != nil {
		store.DummyPasswordCheck(in.Password) // mesmo tempo de resposta com usuário inexistente (não revela quem existe)
	}
	if err != nil || !u.Active || !u.CheckPassword(in.Password) {
		s.tooManyAttempts(ip, true)
		s.Store.Audit(r.Context(), nil, in.Username, "login.falhou", nil, ip)
		writeErr(w, 401, "usuário ou senha incorretos")
		return
	}
	if !s.startSession(w, r, u) {
		return
	}
	s.Store.Audit(r.Context(), &u.ID, u.Username, "login", nil, ip)
	writeJSON(w, 200, u)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.Store.DeleteSession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, userFrom(r))
}

func (s *Server) changeOwnPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	u := userFrom(r)
	full, err := s.Store.UserByID(r.Context(), u.ID)
	if err != nil || !full.CheckPassword(in.Current) {
		writeErr(w, 400, "senha atual incorreta")
		return
	}
	if msg := validatePassword(in.New); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	if err := s.Store.SetPassword(r.Context(), u.ID, in.New); err != nil {
		serverErr(w, err)
		return
	}
	// outras sessões abertas com a senha antiga são encerradas; a atual continua
	cur := ""
	if c, err := r.Cookie(sessionCookie); err == nil {
		cur = c.Value
	}
	s.Store.DeleteUserSessions(r.Context(), u.ID, cur)
	s.record(r, "usuario.trocou_propria_senha", nil)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---------------- usuários (admin) ----------------

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListUsers(r.Context())
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func validRole(role string) bool { return role == "admin" || role == "operator" }

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Name, Password, Role string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if msg := validateNewUser(in.Username, in.Name, in.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	if !validRole(in.Role) {
		writeErr(w, 400, "perfil deve ser admin ou operator")
		return
	}
	u, err := s.Store.CreateUser(r.Context(), in.Username, in.Name, in.Password, in.Role)
	if err != nil {
		storeErr(w, err)
		return
	}
	s.record(r, "usuario.criou", map[string]any{"usuario": u.Username, "perfil": u.Role})
	writeJSON(w, 201, u)
}

func pathID(r *http.Request) int {
	id, _ := strconv.Atoi(chi.URLParam(r, "id"))
	return id
}

// guardLastAdmin impede ficar sem nenhum administrador ativo.
func (s *Server) guardLastAdmin(r *http.Request, target *store.User, newRole string, newActive bool) string {
	if target.Role != "admin" || !target.Active {
		return ""
	}
	if newRole == "admin" && newActive {
		return ""
	}
	n, err := s.Store.CountActiveAdmins(r.Context())
	if err == nil && n <= 1 {
		return "é preciso manter pelo menos um administrador ativo"
	}
	return ""
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   string `json:"name"`
		Role   string `json:"role"`
		Active bool   `json:"active"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if !validRole(in.Role) || strings.TrimSpace(in.Name) == "" {
		writeErr(w, 400, "nome e perfil são obrigatórios")
		return
	}
	target, err := s.Store.UserByID(r.Context(), pathID(r))
	if err != nil {
		storeErr(w, err)
		return
	}
	if me := userFrom(r); me != nil && me.ID == target.ID && (in.Role != target.Role || !in.Active) {
		writeErr(w, 400, "você não pode mudar o perfil nem desativar a sua própria conta (peça a outro administrador)")
		return
	}
	if msg := s.guardLastAdmin(r, target, in.Role, in.Active); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	if err := s.Store.UpdateUser(r.Context(), target.ID, in.Name, in.Role, in.Active); err != nil {
		storeErr(w, err)
		return
	}
	s.record(r, "usuario.alterou", map[string]any{"usuario": target.Username, "perfil": in.Role, "ativo": in.Active})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) resetUserPassword(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if msg := validatePassword(in.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	target, err := s.Store.UserByID(r.Context(), pathID(r))
	if err != nil {
		storeErr(w, err)
		return
	}
	if err := s.Store.SetPassword(r.Context(), target.ID, in.Password); err != nil {
		storeErr(w, err)
		return
	}
	// derruba as sessões abertas do usuário (se for a própria conta, mantém a sessão atual)
	cur := ""
	if c, err := r.Cookie(sessionCookie); err == nil && target.ID == userFrom(r).ID {
		cur = c.Value
	}
	s.Store.DeleteUserSessions(r.Context(), target.ID, cur)
	s.record(r, "usuario.redefiniu_senha", map[string]any{"usuario": target.Username})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	target, err := s.Store.UserByID(r.Context(), pathID(r))
	if err != nil {
		storeErr(w, err)
		return
	}
	if target.ID == userFrom(r).ID {
		writeErr(w, 400, "você não pode excluir o próprio usuário")
		return
	}
	if msg := s.guardLastAdmin(r, target, "", false); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	if err := s.Store.DeleteUser(r.Context(), target.ID); err != nil {
		storeErr(w, err)
		return
	}
	s.record(r, "usuario.excluiu", map[string]any{"usuario": target.Username})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// meta traz o que a interface precisa em todas as telas.
func (s *Server) meta(w http.ResponseWriter, r *http.Request) {
	g := s.Settings.Get().General
	writeJSON(w, 200, map[string]any{
		"version":            buildinfo.Version,
		"system_name":        g.SystemName,
		"timezone":           g.Timezone,
		"silent_after_hours": g.SilentAfterHours,
		"user":               userFrom(r),
		"commit":             buildinfo.Commit,
		"update_available":   s.updateAvailableFor(r),
	})
}
