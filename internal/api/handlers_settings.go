package api

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo"
	"github.com/Kallebe-Assis/QuasarLogs/internal/settings"
	"github.com/Kallebe-Assis/QuasarLogs/internal/system"
)

var startedAt = time.Now()

// webhookURL monta a URL que deve ser cadastrada no NetQuasar.
func (s *Server) webhookURL(r *http.Request) string {
	base := strings.TrimRight(s.Settings.Get().General.PublicURL, "/")
	if base == "" {
		scheme := "http"
		if s.isHTTPS(r) {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/api/v1/integrations/netquasar/devices"
}

func maskSecret(sec string) string {
	if len(sec) <= 10 {
		return "••••"
	}
	return sec[:8] + strings.Repeat("•", 12) + sec[len(sec)-4:]
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	a := s.Settings.Get()
	reveal := r.URL.Query().Get("reveal") == "1"
	if reveal {
		s.record(r, "integracao.exibiu_segredo", nil)
	} else {
		a.NetQuasar.Secret = maskSecret(a.NetQuasar.Secret)
	}
	if a.NetQuasar.APIKey != "" {
		a.NetQuasar.APIKey = maskSecret(a.NetQuasar.APIKey)
	}
	writeJSON(w, 200, map[string]any{
		"settings":    a,
		"webhook_url": s.webhookURL(r),
		"rsyslog": map[string]any{
			"in_sync":          s.Sys.RsyslogInSync(a.Syslog),
			"helper_available": s.Sys.HelperAvailable(),
		},
	})
}

func (s *Server) putGeneral(w http.ResponseWriter, r *http.Request) {
	var in settings.General
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in.SystemName = strings.TrimSpace(in.SystemName)
	if in.SystemName == "" {
		in.SystemName = "Quasar Logs"
	}
	in.PublicURL = strings.TrimRight(strings.TrimSpace(in.PublicURL), "/")
	if in.PublicURL != "" {
		u, err := url.Parse(in.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			writeErr(w, 400, "URL pública inválida: use algo como https://logs.seuprovedor.com.br")
			return
		}
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil || in.Timezone == "" || in.Timezone == "Local" {
		writeErr(w, 400, "fuso horário inválido (ex.: America/Sao_Paulo)")
		return
	}
	if in.SilentAfterHours < 1 || in.SilentAfterHours > 720 {
		writeErr(w, 400, "o alerta de silêncio deve ficar entre 1 e 720 horas")
		return
	}
	if err := s.Settings.Save(r.Context(), "general", in); err != nil {
		serverErr(w, err)
		return
	}
	s.record(r, "config.geral", map[string]any{"nome": in.SystemName, "url_publica": in.PublicURL, "fuso": in.Timezone})
	writeJSON(w, 200, in)
}

func (s *Server) putSyslog(w http.ResponseWriter, r *http.Request) {
	var in settings.Syslog
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if !in.UDPEnabled && !in.TCPEnabled {
		writeErr(w, 400, "ative pelo menos UDP ou TCP")
		return
	}
	for _, p := range []int{in.UDPPort, in.TCPPort} {
		if p < 1 || p > 65535 {
			writeErr(w, 400, "porta inválida (1 a 65535)")
			return
		}
	}
	if ingestPort(s.Cfg.IngestAddr) != 0 && in.TCPEnabled && in.TCPPort == ingestPort(s.Cfg.IngestAddr) {
		writeErr(w, 400, "essa porta TCP é usada internamente pelo Quasar Logs")
		return
	}
	old := s.Settings.Get().Syslog
	if err := s.Settings.Save(r.Context(), "syslog", in); err != nil {
		serverErr(w, err)
		return
	}
	s.Ingest.SetWhitelistEnabled(in.WhitelistEnabled)
	s.record(r, "config.coleta", map[string]any{"udp": in.UDPEnabled, "porta_udp": in.UDPPort, "tcp": in.TCPEnabled,
		"porta_tcp": in.TCPPort, "whitelist": in.WhitelistEnabled})

	resp := map[string]any{"settings": in, "rsyslog_applied": false}
	portsChanged := old.UDPEnabled != in.UDPEnabled || old.UDPPort != in.UDPPort || old.TCPEnabled != in.TCPEnabled || old.TCPPort != in.TCPPort
	if portsChanged || !s.Sys.RsyslogInSync(in) {
		out, err := s.Sys.ApplyRsyslog(r.Context(), in)
		if err != nil {
			resp["rsyslog_error"] = err.Error()
		} else {
			resp["rsyslog_applied"] = true
			resp["rsyslog_output"] = out
			s.record(r, "rsyslog.aplicou", nil)
		}
	}
	writeJSON(w, 200, resp)
}

func ingestPort(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

func (s *Server) putRetention(w http.ResponseWriter, r *http.Request) {
	var in settings.Retention
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if in.Days < 1 || in.Days > 3650 {
		writeErr(w, 400, "a retenção deve ficar entre 1 e 3650 dias")
		return
	}
	if in.MaxDiskPercent < 50 || in.MaxDiskPercent > 98 {
		writeErr(w, 400, "o limite de disco deve ficar entre 50% e 98%")
		return
	}
	if err := s.Settings.Save(r.Context(), "retention", in); err != nil {
		serverErr(w, err)
		return
	}
	s.record(r, "config.retencao", map[string]any{"dias": in.Days, "limite_disco": in.MaxDiskPercent})
	writeJSON(w, 200, in)
}

func (s *Server) putNetQuasar(w http.ResponseWriter, r *http.Request) {
	var in settings.NetQuasar
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	cur := s.Settings.Get().NetQuasar
	in.Secret = cur.Secret // o segredo só muda pelo botão "gerar novo"
	in.APIKey = strings.TrimSpace(in.APIKey)
	if strings.Contains(in.APIKey, "•") { // veio mascarada da tela: mantém a atual
		in.APIKey = cur.APIKey
	}
	if in.PullHours < 0 || in.PullHours > 168 {
		writeErr(w, 400, "intervalo para puxar do NetQuasar: de 0 (desligado) a 168 horas")
		return
	}
	in.NetQuasarURL = strings.TrimRight(strings.TrimSpace(in.NetQuasarURL), "/")
	if in.NetQuasarURL != "" {
		if u, err := url.Parse(in.NetQuasarURL); err != nil || u.Host == "" {
			writeErr(w, 400, "URL do NetQuasar inválida")
			return
		}
	}
	clean := []string{}
	for _, v := range in.AllowedIPs {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if p, err := netip.ParsePrefix(v); err == nil {
			clean = append(clean, p.Masked().String())
		} else if a, err := netip.ParseAddr(v); err == nil {
			clean = append(clean, a.String())
		} else {
			writeErr(w, 400, "IP ou rede inválida na lista de origens: "+v)
			return
		}
	}
	in.AllowedIPs = clean
	if err := s.Settings.Save(r.Context(), "netquasar", in); err != nil {
		serverErr(w, err)
		return
	}
	s.record(r, "config.integracao_netquasar", map[string]any{"ativa": in.Enabled, "origens": clean,
		"url_netquasar": in.NetQuasarURL, "puxar_horas": in.PullHours, "chave_api": in.APIKey != ""})
	in.Secret = maskSecret(in.Secret)
	if in.APIKey != "" {
		in.APIKey = maskSecret(in.APIKey)
	}
	writeJSON(w, 200, in)
}

func (s *Server) rotateSecret(w http.ResponseWriter, r *http.Request) {
	cur := s.Settings.Get().NetQuasar
	cur.Secret = settings.NewSecret()
	if err := s.Settings.Save(r.Context(), "netquasar", cur); err != nil {
		serverErr(w, err)
		return
	}
	s.record(r, "integracao.gerou_novo_segredo", nil)
	writeJSON(w, 200, map[string]string{"secret": cur.Secret})
}

func (s *Server) webhookDeliveries(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListWebhooks(r.Context(), 50)
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

// ---------------- sistema ----------------

func (s *Server) systemInfo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	parts, _ := s.Maint.Partitions(ctx)
	var dbSize int64
	var pgVersion string
	s.Pool.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&dbSize)
	s.Pool.QueryRow(ctx, `SHOW server_version`).Scan(&pgVersion)
	pct, total, free := s.Maint.DiskUsage()
	host, _ := os.Hostname()
	rsyslog, ql := "indisponível", "indisponível"
	if runtime.GOOS == "linux" {
		rsyslog = system.ServiceActive(ctx, "rsyslog")
		ql = system.ServiceActive(ctx, "quasarlogs")
	}
	writeJSON(w, 200, map[string]any{
		"version":          buildinfo.Version,
		"commit":           buildinfo.Commit,
		"build_date":       buildinfo.BuildDate,
		"started_at":       startedAt,
		"hostname":         host,
		"go":               runtime.Version(),
		"os":               runtime.GOOS + "/" + runtime.GOARCH,
		"postgres":         pgVersion,
		"db_size":          dbSize,
		"disk":             map[string]any{"percent": pct, "total": total, "free": free},
		"partitions":       parts,
		"ingest":           s.Ingest.Stats(),
		"nat":              map[string]any{"stats": s.Nat.Stats(), "storage": s.Maint.NatStorage()},
		"maintenance":      s.Maint.Last(),
		"services":         map[string]string{"rsyslog": rsyslog, "quasarlogs": ql},
		"rsyslog_in_sync":  s.Sys.RsyslogInSync(s.Settings.Get().Syslog),
		"rsyslog_conf":     s.Sys.RsyslogConf,
		"helper_available": s.Sys.HelperAvailable(),
	})
}

func (s *Server) rsyslogApply(w http.ResponseWriter, r *http.Request) {
	out, err := s.Sys.ApplyRsyslog(r.Context(), s.Settings.Get().Syslog)
	if err != nil {
		writeErr(w, 500, "falha ao aplicar no rsyslog: "+err.Error())
		return
	}
	s.record(r, "rsyslog.aplicou", nil)
	writeJSON(w, 200, map[string]string{"output": out})
}

func (s *Server) rsyslogRestart(w http.ResponseWriter, r *http.Request) {
	out, err := s.Sys.RestartRsyslog(r.Context())
	if err != nil {
		writeErr(w, 500, "falha ao reiniciar o rsyslog: "+err.Error())
		return
	}
	s.record(r, "rsyslog.reiniciou", nil)
	writeJSON(w, 200, map[string]string{"output": out})
}

func (s *Server) runMaintenance(w http.ResponseWriter, r *http.Request) {
	res := s.Maint.RunOnce(r.Context())
	s.record(r, "manutencao.executou", map[string]any{"apagou": res.Dropped, "disco": res.DiskDrop})
	writeJSON(w, 200, res)
}

// ---------------- rede ----------------

func (s *Server) networkGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Sys.ReadNetwork(r.Context()))
}

func (s *Server) networkApply(w http.ResponseWriter, r *http.Request) {
	var in system.NetworkRequest
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	req, err := system.ValidateNetwork(in)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	_, port, _ := net.SplitHostPort(s.Cfg.HTTPAddr)
	scheme := "http"
	if s.isHTTPS(r) {
		scheme = "https"
	}
	p, err := s.Sys.ApplyNetwork(r.Context(), req, port, scheme)
	if err != nil {
		if errors.Is(err, system.ErrUnavailable) {
			writeErr(w, 501, err.Error())
			return
		}
		writeErr(w, 500, "falha ao aplicar a rede: "+err.Error())
		return
	}
	s.record(r, "rede.aplicou", map[string]any{"interface": req.Iface, "modo": req.Mode, "endereco": req.Address,
		"gateway": req.Gateway, "dns": req.DNS})
	writeJSON(w, 200, map[string]any{"pending": p, "token": p.Token})
}

// ---------------- porta da interface web ----------------

func (s *Server) httpPort() int {
	_, p, err := net.SplitHostPort(s.Cfg.HTTPAddr)
	if err != nil {
		p = strings.TrimPrefix(s.Cfg.HTTPAddr, ":")
	}
	n, _ := strconv.Atoi(p)
	return n
}

func (s *Server) portGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Sys.ReadPort(s.httpPort()))
}

func (s *Server) portApply(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Port int `json:"port"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	cur := s.httpPort()
	if err := system.ValidatePort(in.Port, cur); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	p, err := s.Sys.ApplyPort(r.Context(), in.Port, cur)
	if err != nil {
		if errors.Is(err, system.ErrUnavailable) {
			writeErr(w, 501, err.Error())
			return
		}
		writeErr(w, 400, "falha ao trocar a porta: "+err.Error())
		return
	}
	s.record(r, "porta.aplicou", map[string]any{"de": cur, "para": in.Port})
	writeJSON(w, 200, map[string]any{"token": p.Token, "old_port": p.OldPort, "new_port": p.NewPort, "expires_at": p.ExpiresAt})
}

// portConfirm é público (vale pelo código de uso único): é chamado pela página aberta na porta nova.
func (s *Server) portConfirm(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Sys.ConfirmPort(r.Context(), strings.TrimSpace(in.Token), s.httpPort()); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.Store.Audit(r.Context(), nil, "", "porta.confirmou", map[string]any{"porta": s.httpPort()}, s.clientIP(r))
	writeJSON(w, 200, map[string]any{"ok": true, "port": s.httpPort()})
}

// networkConfirm é público: depois da troca de IP o navegador perde a sessão (outro endereço),
// então a confirmação vale pelo código de uso único gerado na hora de aplicar.
func (s *Server) networkConfirm(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Sys.ConfirmNetwork(r.Context(), strings.TrimSpace(in.Token)); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.Store.Audit(r.Context(), nil, "", "rede.confirmou", nil, s.clientIP(r))
	writeJSON(w, 200, map[string]bool{"ok": true})
}
