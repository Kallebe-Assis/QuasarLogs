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

	"github.com/Kallebe-Assis/QuasarLogs/internal/settings"
	"github.com/Kallebe-Assis/QuasarLogs/internal/system"
)

const partPrefix = "logs_p"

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
	pool     *pgxpool.Pool
	settings *settings.Manager
	diskPath string
	audit    func(ctx context.Context, action string, detail map[string]any)

	mu   sync.Mutex
	last Result
}

func New(pool *pgxpool.Pool, s *settings.Manager, diskPath string, audit func(context.Context, string, map[string]any)) *Worker {
	return &Worker{pool: pool, settings: s, diskPath: diskPath, audit: audit}
}

func (w *Worker) Last() Result {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// Run roda na hora e depois a cada 10 minutos (a retenção só apaga dias inteiros).
func (w *Worker) Run(ctx context.Context) {
	w.RunOnce(ctx)
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.RunOnce(ctx)
		}
	}
}

func (w *Worker) RunOnce(ctx context.Context) Result {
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

// ensurePartitions garante as partições de ontem até daqui a 3 dias.
func (w *Worker) ensurePartitions(ctx context.Context) ([]string, error) {
	existing, err := w.Partitions(ctx)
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
		name := dayName(d)
		if have[name] {
			continue
		}
		q := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF logs FOR VALUES FROM ('%s') TO ('%s')`,
			name, d.Format(time.RFC3339), d.AddDate(0, 0, 1).Format(time.RFC3339))
		if _, err := w.pool.Exec(ctx, q); err != nil {
			return created, fmt.Errorf("criar partição %s: %w", name, err)
		}
		created = append(created, name)
	}
	return created, nil
}

// Partitions lista as partições diárias, da mais antiga para a mais nova.
func (w *Worker) Partitions(ctx context.Context) ([]Partition, error) {
	rows, err := w.pool.Query(ctx, `
		SELECT c.relname, pg_total_relation_size(c.oid), GREATEST(c.reltuples, 0)::bigint
		FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'logs'::regclass AND c.relname LIKE 'logs_p%'`)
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
		if d, err := time.Parse("20060102", strings.TrimPrefix(p.Name, partPrefix)); err == nil {
			p.Day = d.Format("2006-01-02")
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, rows.Err()
}

func (w *Worker) drop(ctx context.Context, name string) error {
	if !strings.HasPrefix(name, partPrefix) {
		return fmt.Errorf("nome de partição inesperado: %s", name)
	}
	_, err := w.pool.Exec(ctx, "DROP TABLE IF EXISTS "+name)
	return err
}

func (w *Worker) applyRetention(ctx context.Context) ([]string, error) {
	days := w.settings.Get().Retention.Days
	if days < 1 {
		return nil, nil
	}
	cutoff := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -days)
	parts, err := w.Partitions(ctx)
	if err != nil {
		return nil, err
	}
	var dropped []string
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
	w.pool.Exec(ctx, `DELETE FROM logs_default WHERE received_at < $1`, cutoff)
	w.pool.Exec(ctx, `DELETE FROM log_stats_hourly WHERE hour < $1`, cutoff)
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

// diskGuard apaga o dia mais antigo enquanto o disco estiver acima do limite.
// Nunca apaga hoje nem ontem.
func (w *Worker) diskGuard(ctx context.Context) ([]string, error) {
	limit := float64(w.settings.Get().Retention.MaxDiskPercent)
	if limit <= 0 || limit >= 100 {
		return nil, nil
	}
	var dropped []string
	keepFrom := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	for i := 0; i < 400; i++ {
		pct, _, _ := w.DiskUsage()
		if pct < 0 || pct < limit {
			break
		}
		parts, err := w.Partitions(ctx)
		if err != nil {
			return dropped, err
		}
		if len(parts) == 0 {
			break
		}
		d, _ := time.Parse("2006-01-02", parts[0].Day)
		if !d.Before(keepFrom) {
			break
		}
		if err := w.drop(ctx, parts[0].Name); err != nil {
			return dropped, err
		}
		dropped = append(dropped, parts[0].Name)
		log.Printf("disco acima de %.0f%%: apaguei %s", limit, parts[0].Name)
	}
	return dropped, nil
}

func (w *Worker) cleanup(ctx context.Context) {
	w.pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now()`)
	w.pool.Exec(ctx, `DELETE FROM unknown_sources WHERE last_seen < now() - interval '30 days'`)
	w.pool.Exec(ctx, `DELETE FROM webhook_deliveries WHERE at < now() - interval '30 days'`)
	w.pool.Exec(ctx, `DELETE FROM audit_events WHERE at < now() - interval '365 days'`)
}
