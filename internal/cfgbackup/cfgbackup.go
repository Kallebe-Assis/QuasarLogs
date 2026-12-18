// Package cfgbackup gera, envia para a Central NQ e importa o backup de configuração do Quasar Logs.
//
// O arquivo (JSON) leva só configuração, nunca logs:
//
//	{"_schema":{"kind":"quasarlogs_configuration","version":1,"exported_at":"…","app_version":"…"},
//	 "sections":{"settings":{"rows":[{"key","value"}]},
//	             "devices":{"rows":[…]},          equipamentos liberados (whitelist)
//	             "device_ips":{"rows":[…]},       IPs extras, ligados pelo IP principal do equipamento
//	             "users":{"rows":[…]}}}           usuários com o hash da senha (bcrypt)
//
// Envio: uma vez por dia (se o último envio aceito tem mais de 24 h) e sempre que a Central pede no check-in
// (backup agendado da Central ou «Fazer backup agora»). O estado do último envio vai no check-in ("config_backup"),
// e é isso que coloca o Quasar Logs no backup agendado da Central.
//
// Importação: nada é apagado; configurações, equipamentos e IPs extras do arquivo são criados ou atualizados.
// Usuários só com a opção marcada (senha volta a ser a do backup).
package cfgbackup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Kallebe-Assis/QuasarLogs/internal/license"
)

const (
	Kind          = "quasarlogs_configuration"
	SchemaVersion = 1
	statusFile    = "central-config-backup.json"
)

// Seções de settings restauradas (as demais chaves são ignoradas na importação).
var settingKeys = map[string]bool{"general": true, "syslog": true, "retention": true, "netquasar": true, "nat": true}

// State é o que vai no check-in da Central e aparece na interface.
type State struct {
	LastTryAt *time.Time `json:"last_try_at,omitempty"`
	LastOKAt  *time.Time `json:"last_ok_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

type bundle struct {
	Schema struct {
		Kind       string `json:"kind"`
		Version    int    `json:"version"`
		ExportedAt string `json:"exported_at"`
		AppVersion string `json:"app_version,omitempty"`
	} `json:"_schema"`
	Sections map[string]struct {
		Rows []json.RawMessage `json:"rows"`
	} `json:"sections"`
}

// Export monta o JSON do backup.
func Export(ctx context.Context, pool *pgxpool.Pool, appVersion string) ([]byte, time.Time, error) {
	now := time.Now().UTC()
	queries := []struct{ name, sql string }{
		{"settings", `SELECT key, value FROM settings ORDER BY key`},
		{"devices", `SELECT host(ip) AS ip, name, description, kind, vendor, enabled, source, external_id, nq_sync_id FROM devices ORDER BY ip`},
		{"device_ips", `SELECT host(x.ip) AS ip, host(d.ip) AS device_ip, x.note FROM device_ips x JOIN devices d ON d.id = x.device_id ORDER BY x.ip`},
		{"users", `SELECT username, name, password_hash, role, active FROM users ORDER BY id`},
	}
	sections := map[string]any{}
	for _, q := range queries {
		var rows json.RawMessage
		if err := pool.QueryRow(ctx, `SELECT COALESCE(json_agg(t), '[]'::json) FROM (`+q.sql+`) t`).Scan(&rows); err != nil {
			return nil, now, fmt.Errorf("%s: %w", q.name, err)
		}
		sections[q.name] = map[string]any{"rows": rows}
	}
	out := map[string]any{
		"_schema":  map[string]any{"kind": Kind, "version": SchemaVersion, "exported_at": now.Format(time.RFC3339), "app_version": appVersion},
		"sections": sections,
	}
	b, err := json.Marshal(out)
	return b, now, err
}

// ImportOptions: o que restaurar além de configurações e equipamentos.
type ImportOptions struct {
	Users bool
}

// ImportResult resume o que foi feito.
type ImportResult struct {
	Settings  int      `json:"settings"`
	Devices   int      `json:"devices"`
	DeviceIPs int      `json:"device_ips"`
	Users     int      `json:"users"`
	Skipped   []string `json:"skipped"`
	Syslog    bool     `json:"syslog_changed"`
}

// Import restaura um backup. Nada é apagado.
func Import(ctx context.Context, pool *pgxpool.Pool, raw []byte, opt ImportOptions) (*ImportResult, error) {
	var b bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, errors.New("arquivo não é um JSON válido")
	}
	if b.Schema.Kind != Kind {
		if b.Schema.Kind == "netquasar_system_configuration" {
			return nil, errors.New("este arquivo é um backup do NetQuasar, não do Quasar Logs")
		}
		return nil, errors.New("arquivo não é um backup de configuração do Quasar Logs")
	}
	if b.Schema.Version > SchemaVersion {
		return nil, fmt.Errorf("backup de uma versão mais nova do Quasar Logs (formato %d): atualize antes de importar", b.Schema.Version)
	}
	res := &ImportResult{Skipped: []string{}}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	skip := func(what string, err error) {
		if len(res.Skipped) < 200 {
			res.Skipped = append(res.Skipped, what+": "+err.Error())
		}
	}
	// cada linha num savepoint: uma linha com conflito não derruba o resto
	each := func(section string, fn func(sp pgx.Tx, row json.RawMessage) (string, error)) {
		for _, row := range b.Sections[section].Rows {
			sp, err := tx.Begin(ctx)
			if err != nil {
				skip(section, err)
				continue
			}
			if what, err := fn(sp, row); err != nil {
				_ = sp.Rollback(ctx)
				skip(what, err)
			} else {
				_ = sp.Commit(ctx)
			}
		}
	}

	each("settings", func(sp pgx.Tx, row json.RawMessage) (string, error) {
		var r struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(row, &r); err != nil {
			return "configuração", err
		}
		if !settingKeys[r.Key] || len(r.Value) == 0 {
			return "configuração " + r.Key, errors.New("seção desconhecida")
		}
		if r.Key == "syslog" {
			res.Syslog = true
		}
		_, err := sp.Exec(ctx, `INSERT INTO settings(key, value, updated_at) VALUES ($1,$2,now())
			ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, r.Key, []byte(r.Value))
		if err == nil {
			res.Settings++
		}
		return "configuração " + r.Key, err
	})

	each("devices", func(sp pgx.Tx, row json.RawMessage) (string, error) {
		var d struct {
			IP          string  `json:"ip"`
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Kind        string  `json:"kind"`
			Vendor      string  `json:"vendor"`
			Enabled     bool    `json:"enabled"`
			Source      string  `json:"source"`
			ExternalID  *string `json:"external_id"`
			NqSyncID    *string `json:"nq_sync_id"`
		}
		if err := json.Unmarshal(row, &d); err != nil {
			return "equipamento", err
		}
		what := "equipamento " + d.IP
		if strings.TrimSpace(d.IP) == "" || strings.TrimSpace(d.Name) == "" {
			return what, errors.New("sem IP ou nome")
		}
		if d.Kind == "" {
			d.Kind = "outro"
		}
		if d.Source == "" {
			d.Source = "manual"
		}
		_, err := sp.Exec(ctx, `INSERT INTO devices(ip,name,description,kind,vendor,enabled,source,external_id,nq_sync_id)
			VALUES ($1::inet,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (ip) DO UPDATE SET name=EXCLUDED.name, description=EXCLUDED.description, kind=EXCLUDED.kind,
				vendor=EXCLUDED.vendor, enabled=EXCLUDED.enabled, source=EXCLUDED.source, external_id=EXCLUDED.external_id,
				nq_sync_id=EXCLUDED.nq_sync_id, updated_at=now()`,
			d.IP, d.Name, d.Description, d.Kind, d.Vendor, d.Enabled, d.Source, d.ExternalID, d.NqSyncID)
		if err == nil {
			res.Devices++
		}
		return what, err
	})

	each("device_ips", func(sp pgx.Tx, row json.RawMessage) (string, error) {
		var x struct {
			IP       string `json:"ip"`
			DeviceIP string `json:"device_ip"`
			Note     string `json:"note"`
		}
		if err := json.Unmarshal(row, &x); err != nil {
			return "IP extra", err
		}
		what := "IP extra " + x.IP
		tag, err := sp.Exec(ctx, `INSERT INTO device_ips(ip, device_id, note)
			SELECT $1::inet, d.id, $3 FROM devices d WHERE d.ip = $2::inet
			ON CONFLICT (ip) DO UPDATE SET device_id=EXCLUDED.device_id, note=EXCLUDED.note`, x.IP, x.DeviceIP, x.Note)
		if err == nil && tag.RowsAffected() == 0 {
			err = errors.New("equipamento " + x.DeviceIP + " não existe")
		}
		if err == nil {
			res.DeviceIPs++
		}
		return what, err
	})

	if opt.Users {
		each("users", func(sp pgx.Tx, row json.RawMessage) (string, error) {
			var u struct {
				Username     string `json:"username"`
				Name         string `json:"name"`
				PasswordHash string `json:"password_hash"`
				Role         string `json:"role"`
				Active       bool   `json:"active"`
			}
			if err := json.Unmarshal(row, &u); err != nil {
				return "usuário", err
			}
			what := "usuário " + u.Username
			if u.Username == "" || u.PasswordHash == "" || (u.Role != "admin" && u.Role != "operator") {
				return what, errors.New("dados incompletos")
			}
			tag, err := sp.Exec(ctx, `UPDATE users SET name=$2, password_hash=$3, role=$4, active=$5 WHERE lower(username)=lower($1)`,
				u.Username, u.Name, u.PasswordHash, u.Role, u.Active)
			if err == nil && tag.RowsAffected() == 0 {
				_, err = sp.Exec(ctx, `INSERT INTO users(username,name,password_hash,role,active) VALUES ($1,$2,$3,$4,$5)`,
					u.Username, u.Name, u.PasswordHash, u.Role, u.Active)
			}
			if err == nil {
				res.Users++
			}
			return what, err
		})
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

// Runner envia o backup para a Central: diário e quando ela pede.
type Runner struct {
	Pool    *pgxpool.Pool
	License *license.Manager
	Version string
	DataDir string

	mu    sync.Mutex
	st    State
	busy  sync.Mutex
	reqCh chan string
}

func NewRunner(pool *pgxpool.Pool, lic *license.Manager, version, dataDir string) *Runner {
	r := &Runner{Pool: pool, License: lic, Version: version, DataDir: dataDir, reqCh: make(chan string, 1)}
	if b, err := os.ReadFile(filepath.Join(dataDir, statusFile)); err == nil {
		_ = json.Unmarshal(b, &r.st)
	}
	return r
}

// State devolve o estado do último envio.
func (r *Runner) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

// Request agenda um envio (pedido da Central); não bloqueia.
func (r *Runner) Request() {
	select {
	case r.reqCh <- "requested":
	default:
	}
}

// Run: confere a cada hora se passou 24 h do último envio aceito; atende os pedidos da Central na hora.
func (r *Runner) Run(ctx context.Context) {
	if !r.License.Ready() {
		return
	}
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	first := time.After(3 * time.Minute)
	for {
		reason := ""
		select {
		case <-ctx.Done():
			return
		case reason = <-r.reqCh:
		case <-first:
		case <-tick.C:
		}
		if reason == "" {
			st := r.State()
			if st.LastOKAt != nil && time.Since(*st.LastOKAt) < 24*time.Hour {
				continue
			}
			// falhou há pouco: tenta de novo só depois de 1 h (o ticker já garante)
			reason = "daily"
		}
		c, cancel := context.WithTimeout(ctx, 5*time.Minute)
		if err := r.Send(c, reason); err != nil {
			log.Printf("backup de configuração: envio para a Central falhou: %v", err)
		} else {
			log.Printf("backup de configuração: enviado para a Central (%s)", reason)
		}
		cancel()
		// o estado novo vai no próximo check-in; se a Central pediu e falhou, ela fica sabendo logo
		if reason == "requested" {
			cc, cancel := context.WithTimeout(ctx, 30*time.Second)
			r.License.CheckNow(cc)
			cancel()
		}
	}
}

// Send gera e envia agora (reason: daily | requested | manual).
func (r *Runner) Send(ctx context.Context, reason string) error {
	if !r.busy.TryLock() {
		return errors.New("já há um envio do backup em andamento")
	}
	defer r.busy.Unlock()
	now := time.Now().UTC()
	raw, at, err := Export(ctx, r.Pool, r.Version)
	if err == nil {
		err = r.License.UploadConfigBackup(ctx, raw, reason, at)
	}
	r.mu.Lock()
	r.st.LastTryAt = &now
	if err != nil {
		r.st.LastError = err.Error()
	} else {
		r.st.LastError = ""
		ok := time.Now().UTC()
		r.st.LastOKAt = &ok
	}
	b, _ := json.Marshal(r.st)
	r.mu.Unlock()
	_ = os.MkdirAll(r.DataDir, 0o750)
	_ = os.WriteFile(filepath.Join(r.DataDir, statusFile), b, 0o600)
	return err
}
