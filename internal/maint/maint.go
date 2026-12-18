// Package maint cuida da manutenção do banco: cria as partições diárias com antecedência,
// apaga os dias além da retenção, protege o disco e limpa tabelas auxiliares.
package maint

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Kallebe-Assis/QuasarLogs/internal/nat"
	"github.com/Kallebe-Assis/QuasarLogs/internal/settings"
	"github.com/Kallebe-Assis/QuasarLogs/internal/system"
)

const partPrefix = "logs_p"

// tabelas particionadas por dia (UTC)
type table struct{ parent, prefix string }

var (
	logsTable = table{"logs", partPrefix}
	natTable  = table{"nat_sessions", "nat_sessions_p"}
)

const (
	natAutoCapPct   = 20 // limite automático do NAT: 20% do disco
	natCriticalFree = 3  // % de disco livre abaixo do qual o NAT pausa
)

// NatStorage é o retrato do espaço usado pelo NAT (medido a cada minuto).
type NatStorage struct {
	At           time.Time   `json:"at"`
	Bytes        int64       `json:"bytes"`
	CapBytes     int64       `json:"cap_bytes"`
	CapAuto      bool        `json:"cap_auto"`
	Rows         int64       `json:"rows_estimate"`
	Partitions   []Partition `json:"partitions"`
	GrowthPerDay int64       `json:"growth_per_day"` // bytes/dia estimado pela partição de ontem (ou de hoje até agora)
}
type Partition struct {
	Name  string `json:"name"`
	Day   string `json:"day"` // AAAA-MM-DD (UTC)
	Bytes int64  `json:"bytes"`
	Rows  int64  `json:"rows_estimate"`
}

type Result struct {
	At       time.Time `json:"at"`
	Created  []string  `json:"created"`
	Dropped  []string  `json:"dropped"`
	DiskDrop []string  `json:"disk_dropped"`
	Error    string    `json:"error,omitempty"`
}

type Worker struct {
	runMu    sync.Mutex // RunOnce (botão e relógio) e natGuard não rodam ao mesmo tempo (CREATE/DROP de partição)
	pool     *pgxpool.Pool
	settings *settings.Manager
	diskPath string
	audit    func(ctx context.Context, action string, detail map[string]any)

	nat *nat.Aggregator

	mu      sync.Mutex
	last    Result
	natLast NatStorage
}

// SetNat liga a guarda de espaço do NAT (pausa/retoma o agrupador).
func (w *Worker) SetNat(a *nat.Aggregator) { w.nat = a }

func (w *Worker) NatStorage() NatStorage {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.natLast
}

func New(pool *pgxpool.Pool, s *settings.Manager, diskPath string, audit func(context.Context, string, map[string]any)) *Worker {
	return &Worker{pool: pool, settings: s, diskPath: diskPath, audit: audit}
}

func (w *Worker) Last() Result {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// Run roda na hora e depois a cada 10 minutos (a retenção só apaga dias inteiros);
// a guarda de espaço do NAT roda a cada minuto.
func (w *Worker) Run(ctx context.Context) {
	w.RunOnce(ctx)
	t := time.NewTicker(10 * time.Minute)
	g := time.NewTicker(time.Minute)
	defer t.Stop()
	defer g.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.RunOnce(ctx)
		case <-g.C:
			if d := w.natGuard(ctx); len(d) > 0 && w.audit != nil {
				w.audit(ctx, "nat.limite_apagou_dias", map[string]any{"particoes": d})
			}
		}
	}
}

func (w *Worker) RunOnce(ctx context.Context) Result {
	w.runMu.Lock()
	defer w.runMu.Unlock()
	res := Result{At: time.Now(), Created: []string{}, Dropped: []string{}, DiskDrop: []string{}}
	var errs []string
	if c, err := w.ensurePartitions(ctx); err != nil {
		errs = append(errs, err.Error())
	} else {
		res.Created = c
	}
	if d, err := w.applyRetention(ctx); err != nil {
		errs = append(errs, err.Error())
	} else {
		res.Dropped = d
	}
	if d, err := w.diskGuard(ctx); err != nil {
		errs = append(errs, err.Error())
	} else {
		res.DiskDrop = d
	}
	if d := w.natGuardLocked(ctx); len(d) > 0 {
		res.DiskDrop = append(res.DiskDrop, d...)
	}
	w.cleanup(ctx)
	res.Error = strings.Join(errs, "; ")
	if res.Error != "" {
		log.Printf("manutenção: %s", res.Error)
	}
	if len(res.Dropped) > 0 && w.audit != nil {
		w.audit(ctx, "retencao.apagou_dias", map[string]any{"particoes": res.Dropped})
	}
	if len(res.DiskDrop) > 0 && w.audit != nil {
		w.audit(ctx, "disco.apagou_dias", map[string]any{"particoes": res.DiskDrop})
	}
	w.mu.Lock()
	w.last = res
	w.mu.Unlock()
	return res
}

func dayName(d time.Time) string { return partPrefix + d.Format("20060102") }

// ensurePartitions garante as partições de ontem até daqui a 3 dias, nas duas tabelas.
func (w *Worker) ensurePartitions(ctx context.Context) ([]string, error) {
	var created []string
	for _, t := range []table{logsTable, natTable} {
		c, err := w.ensurePartitionsOf(ctx, t)
		created = append(created, c...)
		if err != nil {
			return created, err
		}
	}
	return created, nil
}

func (w *Worker) ensurePartitionsOf(ctx context.Context, t table) ([]string, error) {
	existing, err := w.partitionsOf(ctx, t)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, p := range existing {
		have[p.Name] = true
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	var created []string
	for i := -1; i <= 3; i++ {
		d := today.AddDate(0, 0, i)
		name := t.prefix + d.Format("20060102")
		if have[name] {
			continue
		}
		if err := w.createPartition(ctx, t, name, d); err != nil {
			return created, fmt.Errorf("criar partição %s: %w", name, err)
		}
		created = append(created, name)
	}
	return created, nil
}

// createPartition cria a partição do dia. Se a partição padrão já tiver linhas desse dia (serviço parado na
// virada), elas são movidas para a partição nova na mesma transação.
func (w *Worker) createPartition(ctx context.Context, t table, name string, d time.Time) error {
	lo, hi := d.Format(time.RFC3339), d.AddDate(0, 0, 1).Format(time.RFC3339)
	q := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`, name, t.parent, lo, hi)
	_, err := w.pool.Exec(ctx, q)
	if err == nil || !strings.Contains(err.Error(), "default partition") {
		return err
	}
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tmp := name + "_mover"
	def := t.parent + "_default"
	steps := []string{
		fmt.Sprintf(`CREATE TEMP TABLE %s ON COMMIT DROP AS SELECT * FROM %s WHERE received_at >= '%s' AND received_at < '%s'`, tmp, def, lo, hi),
		fmt.Sprintf(`DELETE FROM %s WHERE received_at >= '%s' AND received_at < '%s'`, def, lo, hi),
		q,
		fmt.Sprintf(`INSERT INTO %s SELECT * FROM %s`, t.parent, tmp),
	}
	for _, st := range steps {
		if _, err := tx.Exec(ctx, st); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Partitions lista as partições diárias dos logs, da mais antiga para a mais nova.
func (w *Worker) Partitions(ctx context.Context) ([]Partition, error) {
	return w.partitionsOf(ctx, logsTable)
}

// NatPartitions lista as partições diárias do NAT agrupado.
func (w *Worker) NatPartitions(ctx context.Context) ([]Partition, error) {
	return w.partitionsOf(ctx, natTable)
}

func (w *Worker) partitionsOf(ctx context.Context, t table) ([]Partition, error) {
	rows, err := w.pool.Query(ctx, `
		SELECT c.relname, pg_total_relation_size(c.oid), GREATEST(c.reltuples, 0)::bigint
		FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = $1::regclass AND c.relname LIKE $2`, t.parent, t.prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Partition
	for rows.Next() {
		var p Partition
		if err := rows.Scan(&p.Name, &p.Bytes, &p.Rows); err != nil {
			return nil, err
		}
		if d, err := time.Parse("20060102", strings.TrimPrefix(p.Name, t.prefix)); err == nil {
			p.Day = d.Format("2006-01-02")
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, rows.Err()
}

func (w *Worker) drop(ctx context.Context, name string) error {
	if !strings.HasPrefix(name, partPrefix) && !strings.HasPrefix(name, natTable.prefix) {
		return fmt.Errorf("nome de partição inesperado: %s", name)
	}
	_, err := w.pool.Exec(ctx, "DROP TABLE IF EXISTS "+name)
	return err
}

func (w *Worker) applyRetention(ctx context.Context) ([]string, error) {
	cfg := w.settings.Get()
	var dropped []string
	// NAT: retenção própria (0 = a mesma dos logs)
	natDays := cfg.Nat.RetentionDays
	if natDays < 1 {
		natDays = cfg.Retention.Days
	}
	if natDays >= 1 {
		cut := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -natDays)
		parts, err := w.NatPartitions(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range parts {
			if d, _ := time.Parse("2006-01-02", p.Day); d.Before(cut) {
				if err := w.drop(ctx, p.Name); err != nil {
					return dropped, err
				}
				dropped = append(dropped, p.Name)
			}
		}
		w.execLog(ctx, `DELETE FROM nat_sessions_default WHERE received_at < $1`, cut)
	}

	days := cfg.Retention.Days
	if days < 1 {
		return dropped, nil
	}
	cutoff := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -days)
	parts, err := w.Partitions(ctx)
	if err != nil {
		return dropped, err
	}
	for _, p := range parts {
		d, _ := time.Parse("2006-01-02", p.Day)
		if d.Before(cutoff) {
			if err := w.drop(ctx, p.Name); err != nil {
				return dropped, err
			}
			dropped = append(dropped, p.Name)
		}
	}
	// a partição padrão só recebe datas fora do esperado; limpa pelo mesmo corte
	w.execLog(ctx, `DELETE FROM logs_default WHERE received_at < $1`, cutoff)
	w.execLog(ctx, `DELETE FROM log_stats_hourly WHERE hour < $1`, cutoff)
	return dropped, nil
}

// DiskUsage devolve o percentual usado do disco (ou -1 se não der para medir).
func (w *Worker) DiskUsage() (pct float64, total, free uint64) {
	total, free, err := system.Disk(w.diskPath)
	if err != nil || total == 0 {
		return -1, 0, 0
	}
	return float64(total-free) * 100 / float64(total), total, free
}

// diskGuard apaga o dia mais antigo (dos logs ou do NAT) enquanto o disco estiver acima do limite.
// Nunca apaga hoje nem ontem.
func (w *Worker) diskGuard(ctx context.Context) ([]string, error) {
	limit := float64(w.settings.Get().Retention.MaxDiskPercent)
	if limit <= 0 || limit >= 100 {
		return nil, nil
	}
	var dropped []string
	keepFrom := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	for i := 0; i < 800; i++ {
		pct, _, _ := w.DiskUsage()
		if pct < 0 || pct < limit {
			break
		}
		logs, err := w.Partitions(ctx)
		if err != nil {
			return dropped, err
		}
		nats, err := w.NatPartitions(ctx)
		if err != nil {
			return dropped, err
		}
		var oldest *Partition
		if len(nats) > 0 {
			oldest = &nats[0] // empate: apaga o NAT do dia antes dos logs
		}
		if len(logs) > 0 && (oldest == nil || logs[0].Day < oldest.Day) {
			oldest = &logs[0]
		}
		if oldest == nil {
			break
		}
		d, _ := time.Parse("2006-01-02", oldest.Day)
		if !d.Before(keepFrom) {
			break
		}
		if err := w.drop(ctx, oldest.Name); err != nil {
			return dropped, err
		}
		dropped = append(dropped, oldest.Name)
		log.Printf("disco acima de %.0f%%: apaguei %s", limit, oldest.Name)
	}
	return dropped, nil
}

// natGuard mede o espaço do NAT e aplica o limite: passando do limite, apaga os dias mais antigos do NAT
// (nunca hoje nem ontem); se só hoje e ontem já passam do limite, ou se o disco estiver quase cheio, PAUSA a
// gravação do NAT (os outros logs continuam). Retoma sozinho quando voltar a caber.
func (w *Worker) natGuard(ctx context.Context) []string {
	w.runMu.Lock()
	defer w.runMu.Unlock()
	return w.natGuardLocked(ctx)
}

// natGuardLocked é o natGuard para quem já tem runMu (RunOnce).
func (w *Worker) natGuardLocked(ctx context.Context) []string {
	cfg := w.settings.Get().Nat
	st := NatStorage{At: time.Now()}
	parts, err := w.NatPartitions(ctx)
	if err != nil {
		log.Printf("nat: medir espaço: %v", err)
		return nil
	}
	var defBytes int64
	w.pool.QueryRow(ctx, `SELECT pg_total_relation_size('nat_sessions_default')`).Scan(&defBytes)
	size := func(ps []Partition) (b, r int64) {
		b = defBytes
		for _, p := range ps {
			b += p.Bytes
			r += p.Rows
		}
		return
	}
	_, total, free := w.DiskUsage()
	st.CapBytes = int64(cfg.MaxSizeMB) << 20
	if cfg.MaxSizeMB <= 0 {
		st.CapAuto = true
		st.CapBytes = int64(total) * natAutoCapPct / 100
	}
	st.Bytes, st.Rows = size(parts)

	var dropped []string
	keepFrom := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	if st.CapBytes > 0 && st.Bytes >= st.CapBytes {
		for len(parts) > 0 && st.Bytes >= st.CapBytes*9/10 {
			d, _ := time.Parse("2006-01-02", parts[0].Day)
			if !d.Before(keepFrom) {
				break
			}
			if err := w.drop(ctx, parts[0].Name); err != nil {
				log.Printf("nat: apagar %s: %v", parts[0].Name, err)
				break
			}
			log.Printf("nat: limite de espaço atingido, apaguei o dia %s", parts[0].Day)
			dropped = append(dropped, parts[0].Name)
			parts = parts[1:]
			st.Bytes, st.Rows = size(parts)
		}
	}
	st.Partitions = parts
	today := time.Now().UTC().Truncate(24 * time.Hour)
	for _, p := range parts {
		d, _ := time.Parse("2006-01-02", p.Day)
		if d.Equal(today.AddDate(0, 0, -1)) && p.Bytes > st.GrowthPerDay {
			st.GrowthPerDay = p.Bytes
		}
		if d.Equal(today) && st.GrowthPerDay == 0 {
			if el := time.Since(today); el > 30*time.Minute {
				st.GrowthPerDay = int64(float64(p.Bytes) * float64(24*time.Hour) / float64(el))
			}
		}
	}

	if w.nat != nil {
		freePct := 100.0
		if total > 0 {
			freePct = float64(free) * 100 / float64(total)
		}
		switch {
		case st.CapBytes > 0 && st.Bytes >= st.CapBytes:
			w.nat.SetPaused(true, fmt.Sprintf("limite de espaço do NAT atingido (%s de %s) só com hoje e ontem: aumente o limite ou o disco",
				human(st.Bytes), human(st.CapBytes)))
		case total > 0 && freePct < natCriticalFree:
			w.nat.SetPaused(true, fmt.Sprintf("disco quase cheio (%.1f%% livre)", freePct))
		case w.nat.Stats().Paused:
			// histerese: só retoma com folga
			if (st.CapBytes == 0 || st.Bytes < st.CapBytes*95/100) && (total == 0 || freePct >= natCriticalFree+2) {
				w.nat.SetPaused(false, "")
			}
		}
	}
	w.mu.Lock()
	w.natLast = st
	w.mu.Unlock()
	return dropped
}

func human(b int64) string {
	const u = 1024
	if b < u {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(u), 0
	for n := b / u; n >= u; n /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func (w *Worker) cleanup(ctx context.Context) {
	w.execLog(ctx, `DELETE FROM sessions WHERE expires_at < now()`)
	w.execLog(ctx, `DELETE FROM unknown_sources WHERE last_seen < now() - interval '30 days'`)
	w.execLog(ctx, `DELETE FROM webhook_deliveries WHERE at < now() - interval '30 days'`)
	w.execLog(ctx, `DELETE FROM audit_events WHERE at < now() - interval '365 days'`)
}

// execLog roda uma limpeza e registra a falha (antes o erro sumia e a retenção podia parar sem ninguém saber).
func (w *Worker) execLog(ctx context.Context, q string, args ...any) {
	if _, err := w.pool.Exec(ctx, q, args...); err != nil {
		log.Printf("manutenção: %s: %v", strings.Fields(q)[2], err)
	}
}
