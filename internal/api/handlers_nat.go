package api

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/nat"
	"github.com/Kallebe-Assis/QuasarLogs/internal/settings"
	"github.com/Kallebe-Assis/QuasarLogs/internal/store"
)

func (s *Server) natFilter(r *http.Request) (store.NatFilter, error) {
	q := r.URL.Query()
	f := store.NatFilter{PublicIP: q.Get("public_ip"), PrivateIP: q.Get("private_ip")}
	now := time.Now().UTC()
	f.From, f.To = now.Add(-time.Hour), now.Add(time.Minute)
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
	if v := strings.TrimSpace(q.Get("port")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return f, fmt.Errorf("porta inválida (1 a 65535)")
		}
		f.Port = n
	}
	for _, p := range strings.Split(q.Get("device"), ",") {
		if id, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && id > 0 {
			f.DeviceIDs = append(f.DeviceIDs, id)
		}
	}
	if v := q.Get("limit"); v != "" {
		f.Limit, _ = strconv.Atoi(v)
	}
	// sem IP nem porta a busca percorre tudo do período: limita a 24 h para não varrer meses de NAT
	if f.PublicIP == "" && f.PrivateIP == "" && f.Port == 0 && f.To.Sub(f.From) > 24*time.Hour {
		return f, fmt.Errorf("sem IP nem porta, o período pode ter no máximo 24 horas")
	}
	// um grupo dura no máximo a janela (até 60 min) + a folga da gravação; o índice (ip, received_at) mantém
	// a busca rápida mesmo com essa folga, e last_at >= From deixa o resultado exato
	f.Slack = 62 * time.Minute
	return f, nil
}

func (s *Server) natSearch(w http.ResponseWriter, r *http.Request) {
	f, err := s.natFilter(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	start := time.Now()
	var list any
	n := 0
	if r.URL.Query().Get("group") == "1" {
		// resumo: um por equipamento + IP privado + IP público
		pairs, e := s.Store.SearchNatPairs(r.Context(), f)
		list, n, err = pairs, len(pairs), e
	} else {
		rows, e := s.Store.SearchNat(r.Context(), f)
		list, n, err = rows, len(rows), e
	}
	if err != nil {
		if strings.Contains(err.Error(), "inválid") || strings.Contains(err.Error(), "informe") || strings.Contains(err.Error(), "precisa") {
			writeErr(w, 400, err.Error())
			return
		}
		serverErr(w, err)
		return
	}
	// só registra na auditoria as consultas de verdade (com IP), não a lista que abre com a tela
	if f.PublicIP != "" || f.PrivateIP != "" {
		s.record(r, "nat.consultou", map[string]any{"ip_publico": f.PublicIP, "porta": f.Port, "ip_privado": f.PrivateIP,
			"de": f.From, "ate": f.To, "resultados": n})
	}
	writeJSON(w, 200, map[string]any{"items": list, "took_ms": time.Since(start).Milliseconds()})
}

// natExport baixa o resultado em CSV (para anexar a uma resposta de ofício).
func (s *Server) natExport(w http.ResponseWriter, r *http.Request) {
	f, err := s.natFilter(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	f.Limit = 2000
	if !s.acquireExport(w) {
		return
	}
	defer func() { <-s.exportSem }()
	list, err := s.Store.SearchNat(r.Context(), f)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	loc, err := time.LoadLocation(s.Settings.Get().General.Timezone)
	if err != nil {
		loc = time.UTC
	}
	s.record(r, "nat.exportou", map[string]any{"ip_publico": f.PublicIP, "porta": f.Port, "ip_privado": f.PrivateIP, "resultados": len(list)})
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="nat-%s.csv"`, time.Now().In(loc).Format("20060102-150405")))
	w.Write([]byte("\xef\xbb\xbf"))
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	cw.Write([]string{"primeira_conexao", "ultima_conexao", "fuso", "equipamento", "ip_privado", "ip_publico", "porta_consultada", "portas_no_periodo", "protocolos", "eventos"})
	port := ""
	if f.Port > 0 {
		port = strconv.Itoa(f.Port)
	}
	for _, e := range list {
		ports := make([]string, len(e.Ports))
		for i, p := range e.Ports {
			ports[i] = strconv.Itoa(int(p))
		}
		pl := strings.Join(ports, " ")
		if e.PortCount > len(e.Ports) {
			pl += fmt.Sprintf(" … (+%d)", e.PortCount-len(e.Ports))
		}
		dev := e.DeviceName
		if dev == "" {
			dev = e.SourceIP
		}
		cw.Write([]string{e.First.In(loc).Format("2006-01-02 15:04:05"), e.Last.In(loc).Format("2006-01-02 15:04:05"), loc.String(),
			dev, e.PrivateIP, e.PublicIP, port, pl, e.Protocols, strconv.Itoa(e.Hits)})
	}
	cw.Flush()
}

func (s *Server) natStatus(w http.ResponseWriter, r *http.Request) {
	st := s.Nat.Stats()
	pct, total, free := s.Maint.DiskUsage()
	writeJSON(w, 200, map[string]any{
		"stats":    st,
		"storage":  s.Maint.NatStorage(),
		"settings": s.Settings.Get().Nat,
		"disk":     map[string]any{"percent": pct, "total": total, "free": free},
	})
}

func (s *Server) putNat(w http.ResponseWriter, r *http.Request) {
	var in settings.Nat
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	switch in.Mode {
	case nat.ModeAggregate, nat.ModeRaw, nat.ModeIgnore:
	default:
		writeErr(w, 400, "modo inválido")
		return
	}
	if in.WindowMinutes < 1 || in.WindowMinutes > 60 {
		writeErr(w, 400, "a janela do agrupamento deve ficar entre 1 e 60 minutos")
		return
	}
	if in.RetentionDays < 0 || in.RetentionDays > 3650 {
		writeErr(w, 400, "a retenção do NAT deve ficar entre 0 (igual aos logs) e 3650 dias")
		return
	}
	if in.MaxSizeMB < 0 || in.MaxSizeMB > 100_000_000 {
		writeErr(w, 400, "limite de espaço inválido")
		return
	}
	if err := s.Settings.Save(r.Context(), "nat", in); err != nil {
		serverErr(w, err)
		return
	}
	s.Nat.Configure(in.Mode, in.WindowMinutes)
	s.record(r, "config.nat", map[string]any{"modo": in.Mode, "janela_min": in.WindowMinutes, "retencao_dias": in.RetentionDays, "limite_mb": in.MaxSizeMB})
	writeJSON(w, 200, in)
}
