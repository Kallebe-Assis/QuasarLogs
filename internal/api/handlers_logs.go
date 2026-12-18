package api

import (
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/store"
)

var severityNames = []string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}

// dashboardVolume: gráfico de volume por hora (24 h), dia (30 dias) ou mês (12 meses), no fuso configurado.
func (s *Server) dashboardVolume(w http.ResponseWriter, r *http.Request) {
	by := r.URL.Query().Get("by")
	if by != "day" && by != "month" {
		by = "hour"
	}
	loc, err := time.LoadLocation(s.Settings.Get().General.Timezone)
	if err != nil || loc.String() == "Local" { // "Local" o PostgreSQL não entende
		loc = time.UTC
	}
	pts, err := s.Store.Volume(r.Context(), by, loc)
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"by": by, "points": pts})
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	g := s.Settings.Get().General
	d, err := s.Store.Dashboard(r.Context(), g.SilentAfterHours)
	if err != nil {
		serverErr(w, err)
		return
	}
	pct, total, free := s.Maint.DiskUsage()
	var dbSize int64
	s.Pool.QueryRow(r.Context(), `SELECT pg_database_size(current_database())`).Scan(&dbSize)
	writeJSON(w, 200, map[string]any{
		"summary": d,
		"ingest":  s.Ingest.Stats(),
		"disk":    map[string]any{"percent": pct, "total": total, "free": free},
		"db_size": dbSize,
	})
}

func parseFilter(r *http.Request) (store.LogFilter, error) {
	q := r.URL.Query()
	f := store.LogFilter{MaxSeverity: 7, Limit: 200}
	now := time.Now().UTC()
	f.To = now.Add(time.Minute)
	f.From = now.Add(-time.Hour)
	if v := q.Get("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return f, fmt.Errorf("data inicial inválida")
		}
		f.From = t
	}
	if v := q.Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return f, fmt.Errorf("data final inválida")
		}
		f.To = t
	}
	if !f.From.Before(f.To) {
		return f, fmt.Errorf("a data inicial precisa ser antes da final")
	}
	for _, p := range strings.Split(q.Get("device"), ",") {
		if id, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && id > 0 {
			f.DeviceIDs = append(f.DeviceIDs, id)
		}
	}
	if v := q.Get("severity"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 7 {
			f.MaxSeverity = n
		}
	}
	for _, p := range strings.Split(q.Get("sevs"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n >= 0 && n <= 7 {
			f.Severities = append(f.Severities, n)
		}
	}
	f.Kind = q.Get("kind")
	for _, p := range strings.Split(q.Get("not_device"), ",") {
		if id, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && id > 0 {
			f.NotDeviceIDs = append(f.NotDeviceIDs, id)
		}
	}
	for _, p := range strings.Split(q.Get("facility"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n >= 0 && n <= 23 {
			f.Facilities = append(f.Facilities, n)
		}
	}
	f.AnyText, f.NotText = q.Get("any"), q.Get("not")
	f.NotProgram, f.NotHost = q.Get("not_program"), q.Get("not_host")
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			f.Limit = n
		}
	}
	if f.Limit <= 0 || f.Limit > 1000 { // mesmo limite do store: assim o cursor de "carregar mais" sempre sai certo
		f.Limit = 200
	}
	f.IP, f.Program, f.Host, f.Text = q.Get("ip"), q.Get("program"), q.Get("host"), q.Get("q")
	f.Cursor, f.After = q.Get("cursor"), q.Get("after")
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > store.MaxOffset {
			return f, fmt.Errorf("posição inválida")
		}
		f.Offset = n
	}
	f.FromEnd = q.Get("from_end") == "1"
	return f, nil
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilter(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	start := time.Now()
	list, err := s.Store.QueryLogs(r.Context(), f)
	if err != nil {
		if strings.Contains(err.Error(), "inválid") {
			writeErr(w, 400, err.Error())
			return
		}
		serverErr(w, err)
		return
	}
	next := ""
	if f.After == "" && !f.FromEnd && len(list) == f.Limit && f.Limit > 0 {
		next = store.MakeCursor(list[len(list)-1])
	}
	out := map[string]any{"items": list, "next_cursor": next}
	// count=1: total do filtro (até store.CountCap; acima disso total_capped=true)
	if r.URL.Query().Get("count") == "1" {
		n, capped, err := s.Store.CountLogs(r.Context(), f)
		if err == nil {
			out["total"], out["total_capped"] = n, capped
		}
	}
	out["took_ms"] = time.Since(start).Milliseconds()
	writeJSON(w, 200, out)
}

const exportMax = 2_000_000

func (s *Server) logsExport(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilter(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if !s.acquireExport(w) {
		return
	}
	defer func() { <-s.exportSem }()
	format := r.URL.Query().Get("format")
	if format != "txt" {
		format = "csv"
	}
	loc, err := time.LoadLocation(s.Settings.Get().General.Timezone)
	if err != nil {
		loc = time.UTC
	}
	name := fmt.Sprintf("quasarlogs_%s.%s", time.Now().In(loc).Format("20060102_150405"), format)
	ctype := "text/csv; charset=utf-8"
	if format == "txt" {
		ctype = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)

	bw := bufio.NewWriterSize(w, 64*1024)
	defer bw.Flush()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()

	var cw *csv.Writer
	if format == "csv" {
		bw.WriteString("\xef\xbb\xbf") // BOM: o Excel abre com acentos certos
		cw = csv.NewWriter(bw)
		cw.Comma = ';'
		cw.Write([]string{"data_hora", "equipamento", "ip", "hostname", "severidade", "programa", "mensagem"})
	}
	n, err := s.Store.StreamLogs(ctx, f, exportMax, func(e store.LogEntry) error {
		ts := e.ReceivedAt.In(loc).Format("2006-01-02 15:04:05")
		sev := severityNames[e.Severity&7]
		if cw != nil {
			return cw.Write([]string{ts, e.DeviceName, e.SourceIP, e.Hostname, sev, e.Program, e.Message})
		}
		prog := ""
		if e.Program != "" {
			prog = " " + e.Program + ":"
		}
		_, err := fmt.Fprintf(bw, "%s %s %s [%s]%s %s\n", ts, e.SourceIP, e.Hostname, sev, prog, e.Message)
		return err
	})
	if cw != nil {
		cw.Flush()
	}
	if err != nil {
		fmt.Fprintf(bw, "\n# exportação interrompida: %v\n", err)
	}
	s.record(r, "logs.exportou", map[string]any{"formato": format, "linhas": n})
}

// ---------------- equipamentos ----------------

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListDevices(r.Context())
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) reloadWhitelist(r *http.Request) {
	s.Ingest.ReloadWhitelist(r.Context())
}

func (s *Server) createDevice(w http.ResponseWriter, r *http.Request) {
	var in store.DeviceInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	d, err := s.Store.CreateDevice(r.Context(), in)
	if err != nil {
		if err.Error() == "IP inválido" {
			writeErr(w, 400, err.Error())
			return
		}
		storeErr(w, err)
		return
	}
	s.reloadWhitelist(r)
	s.record(r, "equipamento.criou", map[string]any{"ip": d.IP, "nome": d.Name})
	writeJSON(w, 201, d)
}

func (s *Server) updateDevice(w http.ResponseWriter, r *http.Request) {
	var in store.DeviceInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	d, err := s.Store.UpdateDevice(r.Context(), pathID(r), in)
	if err != nil {
		if err.Error() == "IP inválido" {
			writeErr(w, 400, err.Error())
			return
		}
		storeErr(w, err)
		return
	}
	s.reloadWhitelist(r)
	s.record(r, "equipamento.alterou", map[string]any{"ip": d.IP, "nome": d.Name, "ativo": d.Enabled})
	writeJSON(w, 200, d)
}

func (s *Server) deleteDevice(w http.ResponseWriter, r *http.Request) {
	d, err := s.Store.DeviceByID(r.Context(), pathID(r))
	if err != nil {
		storeErr(w, err)
		return
	}
	if err := s.Store.DeleteDevice(r.Context(), d.ID); err != nil {
		storeErr(w, err)
		return
	}
	s.reloadWhitelist(r)
	s.record(r, "equipamento.excluiu", map[string]any{"ip": d.IP, "nome": d.Name})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) listUnknown(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListUnknown(r.Context())
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) approveUnknown(w http.ResponseWriter, r *http.Request) {
	var in store.DeviceInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in.Enabled = true
	d, err := s.Store.CreateDevice(r.Context(), in)
	if err != nil {
		if err.Error() == "IP inválido" {
			writeErr(w, 400, err.Error())
			return
		}
		storeErr(w, err)
		return
	}
	s.reloadWhitelist(r)
	s.record(r, "equipamento.autorizou_desconhecido", map[string]any{"ip": d.IP, "nome": d.Name})
	writeJSON(w, 201, d)
}

func (s *Server) dismissUnknown(w http.ResponseWriter, r *http.Request) {
	var in struct{ IP string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Store.DeleteUnknown(r.Context(), in.IP); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// acquireExport reserva uma das 2 vagas de exportação; sem vaga, responde 429.
func (s *Server) acquireExport(w http.ResponseWriter) bool {
	select {
	case s.exportSem <- struct{}{}:
		return true
	default:
		writeErr(w, 429, "já há 2 exportações em andamento; tente de novo em alguns minutos")
		return false
	}
}
