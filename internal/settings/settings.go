// Package settings guarda as configurações editáveis pela interface (tabela settings,
// uma linha por seção) e mantém uma cópia em memória para leitura rápida.
package settings

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type General struct {
	SystemName       string `json:"system_name"`
	PublicURL        string `json:"public_url"`         // ex.: https://logs.provedor.com.br (usada para montar a URL do webhook)
	Timezone         string `json:"timezone"`           // fuso usado na exibição e na exportação
	SilentAfterHours int    `json:"silent_after_hours"` // equipamento sem logs há mais que isso = "silencioso"
}

type Syslog struct {
	UDPEnabled       bool `json:"udp_enabled"`
	UDPPort          int  `json:"udp_port"`
	TCPEnabled       bool `json:"tcp_enabled"`
	TCPPort          int  `json:"tcp_port"`
	WhitelistEnabled bool `json:"whitelist_enabled"` // desligado = aceita qualquer IP (modo aprendizado)
}

type Retention struct {
	Days           int `json:"days"`
	MaxDiskPercent int `json:"max_disk_percent"` // acima disso apaga os dias mais antigos
}

type NetQuasar struct {
	Enabled            bool     `json:"enabled"`
	Secret             string   `json:"secret"`
	NetQuasarURL       string   `json:"netquasar_url"`
	AllowedIPs         []string `json:"allowed_ips"`             // vazio = qualquer origem (a assinatura continua obrigatória)
	DisableMissingSync bool     `json:"disable_missing_on_sync"` // na sincronização completa, desativa o que não veio
	// Puxar a lista do NetQuasar (garantia caso algum webhook se perca). Só roda com a URL preenchida.
	// Sem chave: assinado com o segredo do webhook. Com chave (NETQUASAR_API_KEYS): /devices/export.json.
	APIKey    string `json:"api_key"`
	PullHours int    `json:"pull_hours"` // a cada quantas horas puxa (0 = só pelo botão)
}

// Nat controla o agrupamento dos logs de NAT por conexão (CGNAT).
type Nat struct {
	Mode          string `json:"mode"`           // aggregate (agrupa) | raw (cada linha nos logs) | ignore (descarta)
	WindowMinutes int    `json:"window_minutes"` // janela do agrupamento (1..60)
	RetentionDays int    `json:"retention_days"` // 0 = a mesma retenção dos logs
	MaxSizeMB     int    `json:"max_size_mb"`    // limite de espaço do NAT; 0 = 20% do disco
}

type All struct {
	General   General   `json:"general"`
	Syslog    Syslog    `json:"syslog"`
	Retention Retention `json:"retention"`
	NetQuasar NetQuasar `json:"netquasar"`
	Nat       Nat       `json:"nat"`
}

func Defaults() All {
	return All{
		General:   General{SystemName: "Quasar Logs", Timezone: "America/Sao_Paulo", SilentAfterHours: 24},
		Syslog:    Syslog{UDPEnabled: true, UDPPort: 514, TCPEnabled: true, TCPPort: 514, WhitelistEnabled: true},
		Retention: Retention{Days: 90, MaxDiskPercent: 90},
		NetQuasar: NetQuasar{Enabled: true, AllowedIPs: []string{}, DisableMissingSync: true, PullHours: 24},
		Nat:       Nat{Mode: "aggregate", WindowMinutes: 5},
	}
}

type Manager struct {
	pool *pgxpool.Pool
	mu   sync.RWMutex
	cur  All
	subs []func(All)
}

func NewManager(pool *pgxpool.Pool) *Manager { return &Manager{pool: pool, cur: Defaults()} }

// Load lê todas as seções do banco por cima dos padrões. Gera o segredo do webhook na primeira vez.
func (m *Manager) Load(ctx context.Context) error {
	a := Defaults()
	sections := map[string]any{"general": &a.General, "syslog": &a.Syslog, "retention": &a.Retention, "netquasar": &a.NetQuasar, "nat": &a.Nat}
	for key, dst := range sections {
		var raw []byte
		err := m.pool.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, key).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return err
		}
	}
	if a.NetQuasar.AllowedIPs == nil {
		a.NetQuasar.AllowedIPs = []string{}
	}
	m.mu.Lock()
	m.cur = a
	m.mu.Unlock()
	if a.NetQuasar.Secret == "" {
		a.NetQuasar.Secret = NewSecret()
		return m.Save(ctx, "netquasar", a.NetQuasar)
	}
	return nil
}

func (m *Manager) Get() All {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.cur
	c.NetQuasar.AllowedIPs = append([]string{}, m.cur.NetQuasar.AllowedIPs...)
	return c
}

// Reload relê tudo do banco (depois de importar um backup) e avisa quem acompanha as mudanças.
func (m *Manager) Reload(ctx context.Context) error {
	if err := m.Load(ctx); err != nil {
		return err
	}
	m.mu.RLock()
	subs := append([]func(All){}, m.subs...)
	m.mu.RUnlock()
	cur := m.Get()
	for _, f := range subs {
		f(cur)
	}
	return nil
}

// OnChange registra uma função chamada depois de cada gravação.
func (m *Manager) OnChange(f func(All)) {
	m.mu.Lock()
	m.subs = append(m.subs, f)
	m.mu.Unlock()
}

// Save grava uma seção ("general", "syslog", "retention", "netquasar", "nat").
func (m *Manager) Save(ctx context.Context, section string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := m.pool.Exec(ctx, `INSERT INTO settings(key, value, updated_at) VALUES($1,$2,now())
		ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, section, raw); err != nil {
		return err
	}
	m.mu.Lock()
	switch section {
	case "general":
		m.cur.General = v.(General)
	case "syslog":
		m.cur.Syslog = v.(Syslog)
	case "retention":
		m.cur.Retention = v.(Retention)
	case "netquasar":
		m.cur.NetQuasar = v.(NetQuasar)
	case "nat":
		m.cur.Nat = v.(Nat)
	}
	subs := append([]func(All){}, m.subs...)
	m.mu.Unlock()
	cur := m.Get()
	for _, f := range subs {
		f(cur)
	}
	return nil
}

func NewSecret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return "qls_" + hex.EncodeToString(b)
}
