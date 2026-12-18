package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo"
	"github.com/Kallebe-Assis/QuasarLogs/internal/cfgbackup"
)

// Backup de configuração (Configurações → Backup): estado do envio para a Central NQ, enviar agora,
// baixar o arquivo e importar (restaurar).

const configImportMax = 64 << 20

// GET /settings/config-backup
func (s *Server) configBackupStatus(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"central": s.License.Ready()}
	if s.Backup != nil {
		out["state"] = s.Backup.State()
	}
	writeJSON(w, 200, out)
}

// POST /settings/config-backup/send
func (s *Server) configBackupSend(w http.ResponseWriter, r *http.Request) {
	if s.Backup == nil || !s.License.Ready() {
		writeErr(w, 400, "sem licença da Central NQ configurada: não há para onde enviar o backup (baixe o arquivo)")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Minute)
	defer cancel()
	err := s.Backup.Send(ctx, "manual")
	s.record(r, "backup.enviou_central", map[string]any{"ok": err == nil})
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "state": s.Backup.State()})
}

// GET /settings/config-export — o mesmo arquivo que vai para a Central (contém segredos e hashes de senha).
func (s *Server) configExport(w http.ResponseWriter, r *http.Request) {
	raw, at, err := cfgbackup.Export(r.Context(), s.Pool, buildinfo.Version)
	if err != nil {
		serverErr(w, err)
		return
	}
	s.record(r, "backup.baixou", nil)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="quasarlogs-config-%s.json"`, at.Local().Format("20060102-1504")))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
}

// POST /settings/config-import?users=1 — corpo = o arquivo .json (baixado daqui ou da Central).
func (s *Server) configImport(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, configImportMax+1))
	if err != nil {
		writeErr(w, 400, "não consegui ler o arquivo")
		return
	}
	if len(raw) > configImportMax {
		writeErr(w, 413, "arquivo grande demais")
		return
	}
	ctx := r.Context()
	res, err := cfgbackup.Import(ctx, s.Pool, raw, cfgbackup.ImportOptions{Users: r.URL.Query().Get("users") == "1"})
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// aplica as configurações importadas no que está rodando
	if err := s.Settings.Reload(ctx); err != nil {
		serverErr(w, err)
		return
	}
	cur := s.Settings.Get()
	s.Ingest.SetWhitelistEnabled(cur.Syslog.WhitelistEnabled)
	s.Nat.Configure(cur.Nat.Mode, cur.Nat.WindowMinutes)
	out := map[string]any{"result": res}
	if res.Syslog && s.Sys.HelperAvailable() && !s.Sys.RsyslogInSync(cur.Syslog) {
		if o, err := s.Sys.ApplyRsyslog(ctx, cur.Syslog); err != nil {
			out["rsyslog_error"] = err.Error()
		} else {
			out["rsyslog_applied"] = true
			out["rsyslog_output"] = o
		}
	}
	s.record(r, "backup.importou", map[string]any{"configuracoes": res.Settings, "equipamentos": res.Devices,
		"ips_extras": res.DeviceIPs, "usuarios": res.Users, "ignorados": len(res.Skipped)})
	writeJSON(w, 200, out)
}
