package store

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type LogEntry struct {
	ID         int64      `json:"id"`
	ReceivedAt time.Time  `json:"received_at"`
	ReportedAt *time.Time `json:"reported_at"`
	DeviceID   *int32     `json:"device_id"`
	DeviceName string     `json:"device_name"`
	SourceIP   string     `json:"source_ip"`
	Hostname   string     `json:"hostname"`
	Facility   int16      `json:"facility"`
	Severity   int16      `json:"severity"`
	Program    string     `json:"program"`
	Message    string     `json:"message"`
}

// LogFilter são os filtros da tela de logs (e da exportação).
type LogFilter struct {
	From, To    time.Time
	DeviceIDs   []int
	IP          string // IP ou rede CIDR
	MaxSeverity int    // 0..7; mostra a severidade escolhida e as mais graves
	Program     string
	Host        string
	Text        string // termos: todos precisam aparecer; "frase exata"; -palavra exclui
	Kind        string // tipo de equipamento (olt, mikrotik...); vários separados por vírgula
	// filtros avançados (modal de filtros da tela de logs)
	NotDeviceIDs []int  // esconde estes equipamentos
	Facilities   []int  // facility exata (0..23)
	AnyText      string // pelo menos um destes termos aparece
	NotText      string // nenhum destes termos aparece
	NotProgram   string // programa NÃO contém
	NotHost      string // hostname NÃO contém
	Severities   []int  // severidades exatas (se informado, substitui MaxSeverity)
	Cursor       string // "unixnano:id" (página seguinte, mais antiga)
	After        string // "unixnano:id" (só os mais novos, para o modo ao vivo)
	Limit        int
	Offset       int  // pula N logs (paginação por número de página)
	FromEnd      bool // conta a posição a partir do mais antigo (página final sem varrer tudo)
}

// CountCap é até onde o total é contado exatamente; acima disso a tela mostra "200.000+".
const CountCap = 200_000

// MaxOffset limita o quanto se pode pular (de cada ponta) numa consulta.
const MaxOffset = CountCap

func parseCursor(c string) (time.Time, int64, error) {
	a, b, ok := strings.Cut(c, ":")
	if !ok {
		return time.Time{}, 0, errors.New("cursor inválido")
	}
	ns, err1 := strconv.ParseInt(a, 10, 64)
	id, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil {
		return time.Time{}, 0, errors.New("cursor inválido")
	}
	return time.Unix(0, ns).UTC(), id, nil
}

func MakeCursor(e LogEntry) string {
	return fmt.Sprintf("%d:%d", e.ReceivedAt.UnixNano(), e.ID)
}

func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

// where monta o WHERE com parâmetros posicionais.
func (f *LogFilter) where() (string, []any, error) {
	conds := []string{"l.received_at >= $1", "l.received_at < $2"}
	args := []any{f.From, f.To}
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if len(f.DeviceIDs) > 0 {
		add("l.device_id = ANY(?)", f.DeviceIDs)
	}
	if ip := strings.TrimSpace(f.IP); ip != "" {
		if p, err := netip.ParsePrefix(ip); err == nil {
			add("l.source_ip <<= ?", p.Masked())
		} else if a, err := netip.ParseAddr(ip); err == nil {
			add("l.source_ip = ?", netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
		} else {
			return "", nil, errors.New("IP ou rede inválida")
		}
	}
	if len(f.Severities) > 0 {
		add("l.severity = ANY(?)", f.Severities)
	} else if f.MaxSeverity >= 0 && f.MaxSeverity < 7 {
		add("l.severity <= ?", f.MaxSeverity)
	}
	var kinds []string
	for _, k := range strings.Split(f.Kind, ",") {
		if k = strings.TrimSpace(k); k != "" {
			kinds = append(kinds, k)
		}
	}
	if len(kinds) > 0 {
		add("l.device_id IN (SELECT id FROM devices WHERE kind = ANY(?))", kinds)
	}
	if len(f.NotDeviceIDs) > 0 {
		add("(l.device_id IS NULL OR NOT (l.device_id = ANY(?)))", f.NotDeviceIDs)
	}
	if len(f.Facilities) > 0 {
		add("l.facility = ANY(?)", f.Facilities)
	}
	if s := strings.TrimSpace(f.Program); s != "" {
		add("l.program ILIKE ?", likeEscape(s))
	}
	if s := strings.TrimSpace(f.NotProgram); s != "" {
		add("l.program NOT ILIKE ?", likeEscape(s))
	}
	if s := strings.TrimSpace(f.Host); s != "" {
		add("l.hostname ILIKE ?", likeEscape(s))
	}
	if s := strings.TrimSpace(f.NotHost); s != "" {
		add("l.hostname NOT ILIKE ?", likeEscape(s))
	}
	inc, exc := SearchTerms(f.Text)
	// "não contém": cada termo (ou "frase") vira uma exclusão
	notInc, notExc := SearchTerms(f.NotText)
	exc = append(exc, append(notInc, notExc...)...)
	for _, t := range inc {
		add("l.message ILIKE ?", likeEscape(t))
	}
	for _, t := range exc {
		add("l.message NOT ILIKE ?", likeEscape(t))
	}
	// "qualquer um": basta um dos termos aparecer
	if anyInc, _ := SearchTerms(f.AnyText); len(anyInc) > 0 {
		pats := make([]string, len(anyInc))
		for i, t := range anyInc {
			pats[i] = likeEscape(t)
		}
		add("l.message ILIKE ANY(?)", pats)
	}
	return strings.Join(conds, " AND "), args, nil
}

const logSelect = `SELECT l.id, l.received_at, l.reported_at, l.device_id, COALESCE(d.name, ''), host(l.source_ip),
	l.hostname, l.facility, l.severity, l.program, l.message
	FROM logs l LEFT JOIN devices d ON d.id = l.device_id`

func scanLogs(rows pgx.Rows) ([]LogEntry, error) {
	defer rows.Close()
	out := []LogEntry{}
	for rows.Next() {
		var e LogEntry
		if err := rows.Scan(&e.ID, &e.ReceivedAt, &e.ReportedAt, &e.DeviceID, &e.DeviceName, &e.SourceIP,
			&e.Hostname, &e.Facility, &e.Severity, &e.Program, &e.Message); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// QueryLogs devolve uma página, do mais novo para o mais antigo.
func (s *Store) QueryLogs(ctx context.Context, f LogFilter) ([]LogEntry, error) {
	where, args, err := f.where()
	if err != nil {
		return nil, err
	}
	order := "ORDER BY l.received_at DESC, l.id DESC"
	if f.After != "" {
		t, id, err := parseCursor(f.After)
		if err != nil {
			return nil, err
		}
		args = append(args, t, id)
		where += fmt.Sprintf(" AND (l.received_at, l.id) > ($%d, $%d)", len(args)-1, len(args))
		order = "ORDER BY l.received_at ASC, l.id ASC"
	} else if f.Cursor != "" {
		t, id, err := parseCursor(f.Cursor)
		if err != nil {
			return nil, err
		}
		args = append(args, t, id)
		where += fmt.Sprintf(" AND (l.received_at, l.id) < ($%d, $%d)", len(args)-1, len(args))
	} else if f.FromEnd {
		order = "ORDER BY l.received_at ASC, l.id ASC"
	}
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	offset := ""
	if f.Offset > 0 && f.After == "" {
		offset = fmt.Sprintf(" OFFSET %d", min(f.Offset, MaxOffset))
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	rows, err := s.Pool.Query(ctx, fmt.Sprintf("%s WHERE %s %s LIMIT %d%s", logSelect, where, order, f.Limit, offset), args...)
	if err != nil {
		return nil, err
	}
	list, err := scanLogs(rows)
	if err != nil {
		return nil, err
	}
	if f.After != "" || (f.FromEnd && f.Cursor == "") { // devolve sempre do mais novo para o mais antigo
		for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
			list[i], list[j] = list[j], list[i]
		}
	}
	return list, nil
}

// CountLogs conta os logs do filtro (sem cursor/posição) até CountCap. capped=true quando há mais que isso.
func (s *Store) CountLogs(ctx context.Context, f LogFilter) (int64, bool, error) {
	where, args, err := f.where()
	if err != nil {
		return 0, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var n int64
	err = s.Pool.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM (SELECT 1 FROM logs l WHERE %s LIMIT %d) s", where, CountCap+1), args...).Scan(&n)
	if err != nil {
		return 0, false, err
	}
	if n > CountCap {
		return CountCap, true, nil
	}
	return n, false, nil
}

// StreamLogs percorre todos os logs do filtro (exportação), chamando fn para cada um.
func (s *Store) StreamLogs(ctx context.Context, f LogFilter, max int, fn func(LogEntry) error) (int, error) {
	where, args, err := f.where()
	if err != nil {
		return 0, err
	}
	rows, err := s.Pool.Query(ctx, fmt.Sprintf("%s WHERE %s ORDER BY l.received_at ASC, l.id ASC LIMIT %d", logSelect, where, max), args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var e LogEntry
		if err := rows.Scan(&e.ID, &e.ReceivedAt, &e.ReportedAt, &e.DeviceID, &e.DeviceName, &e.SourceIP,
			&e.Hostname, &e.Facility, &e.Severity, &e.Program, &e.Message); err != nil {
			return n, err
		}
		if err := fn(e); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

// ---------------- dashboard ----------------

type HourPoint struct {
	Hour  time.Time `json:"hour"`
	Count int64     `json:"count"`
	Bad   int64     `json:"bad"` // severidade 0..3 (erro ou pior)
}

type TopDevice struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	IP    string `json:"ip"`
	Count int64  `json:"count"`
	Bad   int64  `json:"bad"`
}

type Dashboard struct {
	DevicesTotal   int         `json:"devices_total"`
	DevicesEnabled int         `json:"devices_enabled"`
	Active15m      int         `json:"active_15m"`
	Silent         int         `json:"silent"`
	Never          int         `json:"never"`
	Unknown24h     int         `json:"unknown_24h"`
	Logs24h        int64       `json:"logs_24h"`
	BySeverity     [8]int64    `json:"by_severity"`
	Hourly         []HourPoint `json:"hourly"`
	Top            []TopDevice `json:"top"`
}

func (s *Store) Dashboard(ctx context.Context, silentHours int) (*Dashboard, error) {
	d := &Dashboard{Hourly: []HourPoint{}, Top: []TopDevice{}}
	if silentHours <= 0 {
		silentHours = 24
	}
	err := s.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE enabled),
		count(*) FILTER (WHERE enabled AND last_log_at > now() - interval '15 minutes'),
		count(*) FILTER (WHERE enabled AND last_log_at IS NOT NULL AND last_log_at < now() - make_interval(hours => $1)),
		count(*) FILTER (WHERE enabled AND last_log_at IS NULL)
		FROM devices`, silentHours).Scan(&d.DevicesTotal, &d.DevicesEnabled, &d.Active15m, &d.Silent, &d.Never)
	if err != nil {
		return nil, err
	}
	s.Pool.QueryRow(ctx, `SELECT count(*) FROM unknown_sources u WHERE u.last_seen > now() - interval '24 hours' AND NOT EXISTS (SELECT 1 FROM devices d WHERE d.ip = u.ip) AND NOT EXISTS (SELECT 1 FROM device_ips x WHERE x.ip = u.ip)`).Scan(&d.Unknown24h)

	since := time.Now().UTC().Truncate(time.Hour).Add(-23 * time.Hour)
	rows, err := s.Pool.Query(ctx, `SELECT severity, sum(count)::bigint FROM log_stats_hourly WHERE hour >= $1 GROUP BY severity`, since)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sev int16
		var n int64
		if err := rows.Scan(&sev, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if sev >= 0 && sev < 8 {
			d.BySeverity[sev] = n
			d.Logs24h += n
		}
	}
	rows.Close()

	byHour := map[time.Time]*HourPoint{}
	for i := 0; i < 24; i++ {
		h := since.Add(time.Duration(i) * time.Hour)
		d.Hourly = append(d.Hourly, HourPoint{Hour: h})
	}
	for i := range d.Hourly {
		byHour[d.Hourly[i].Hour] = &d.Hourly[i]
	}
	rows, err = s.Pool.Query(ctx, `SELECT hour, sum(count)::bigint, COALESCE(sum(count) FILTER (WHERE severity <= 3), 0)::bigint
		FROM log_stats_hourly WHERE hour >= $1 GROUP BY hour`, since)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var h time.Time
		var n, bad int64
		if err := rows.Scan(&h, &n, &bad); err != nil {
			rows.Close()
			return nil, err
		}
		if p := byHour[h.UTC()]; p != nil {
			p.Count, p.Bad = n, bad
		}
	}
	rows.Close()

	rows, err = s.Pool.Query(ctx, `SELECT d.id, d.name, host(d.ip), sum(s.count)::bigint, COALESCE(sum(s.count) FILTER (WHERE s.severity <= 3), 0)::bigint
		FROM log_stats_hourly s JOIN devices d ON d.id = s.device_id
		WHERE s.hour >= $1 GROUP BY d.id ORDER BY 4 DESC LIMIT 8`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t TopDevice
		if err := rows.Scan(&t.ID, &t.Name, &t.IP, &t.Count, &t.Bad); err != nil {
			return nil, err
		}
		d.Top = append(d.Top, t)
	}
	return d, rows.Err()
}

// SearchTerms separa a pesquisa em termos: palavras soltas e "frases entre aspas" precisam
// aparecer (em qualquer ordem); termos com - na frente não podem aparecer.
func SearchTerms(q string) (include, exclude []string) {
	q = strings.TrimSpace(q)
	for q != "" {
		neg := false
		if strings.HasPrefix(q, "-") && len(q) > 1 && q[1] != ' ' {
			neg = true
			q = q[1:]
		}
		var term string
		if strings.HasPrefix(q, `"`) {
			end := strings.Index(q[1:], `"`)
			if end < 0 {
				term, q = q[1:], ""
			} else {
				term, q = q[1:end+1], q[end+2:]
			}
		} else {
			i := strings.IndexAny(q, " \t")
			if i < 0 {
				term, q = q, ""
			} else {
				term, q = q[:i], q[i+1:]
			}
		}
		q = strings.TrimSpace(q)
		term = strings.TrimSpace(term)
		if term == "" || len(include)+len(exclude) >= 10 {
			continue
		}
		if neg {
			exclude = append(exclude, term)
		} else {
			include = append(include, term)
		}
	}
	return
}

// Volume conta os logs por hora (últimas 24 h), dia (últimos 30 dias) ou mês (últimos 12 meses), no fuso loc.
// Vem de log_stats_hourly, que segue a retenção dos logs: dias e meses mais antigos que ela saem zerados.
func (s *Store) Volume(ctx context.Context, by string, loc *time.Location) ([]HourPoint, error) {
	now := time.Now().In(loc)
	var starts []time.Time
	var format, sqlFmt string
	switch by {
	case "day":
		d0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		for i := 29; i >= 0; i-- {
			starts = append(starts, d0.AddDate(0, 0, -i))
		}
		format, sqlFmt = "2006-01-02", "YYYY-MM-DD"
	case "month":
		m0 := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		for i := 11; i >= 0; i-- {
			starts = append(starts, m0.AddDate(0, -i, 0))
		}
		format, sqlFmt = "2006-01", "YYYY-MM"
	default:
		h0 := now.Truncate(time.Hour)
		for i := 23; i >= 0; i-- {
			starts = append(starts, h0.Add(-time.Duration(i)*time.Hour))
		}
		format, sqlFmt = "2006-01-02T15", `YYYY-MM-DD"T"HH24`
	}
	pts := make([]HourPoint, len(starts))
	idx := map[string]*HourPoint{}
	for i, t := range starts {
		pts[i] = HourPoint{Hour: t.UTC()}
		idx[t.Format(format)] = &pts[i]
	}
	rows, err := s.Pool.Query(ctx, `SELECT to_char(hour AT TIME ZONE $2, '`+sqlFmt+`') k, sum(count)::bigint,
		COALESCE(sum(count) FILTER (WHERE severity <= 3), 0)::bigint
		FROM log_stats_hourly WHERE hour >= $1 GROUP BY k`, starts[0].UTC(), loc.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n, bad int64
		if err := rows.Scan(&k, &n, &bad); err != nil {
			return nil, err
		}
		if p := idx[k]; p != nil {
			p.Count, p.Bad = n, bad
		}
	}
	return pts, rows.Err()
}
