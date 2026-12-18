// Package license liga o Quasar Logs à Central NQ (licença), no mesmo protocolo do NetQuasar
// (Central-NetQuasar/docs/PROTOCOLO.md, seção «Projetos»).
//
// Na inicialização e a cada ~5 min o Quasar Logs envia um check-in assinado por HMAC com a chave de licença do
// servidor (32 caracteres; a chave nunca trafega) e o nome do projeto ("project":"QuasarLogs"). A Central
// responde com um payload assinado em Ed25519 dizendo se o acesso está liberado. Só respostas assinadas pela
// chave privada da Central, para esta chave e com o nonce do pedido são aceitas.
//
// Sem contato com a Central vale a última resposta válida (license-state.json na pasta de dados) até o
// valid_until (72 h). Bloqueado → a API responde 403 {"error":"license_blocked"} (menos saúde, estado da licença
// e configuração inicial), o webhook do NetQuasar é recusado e a interface mostra a tela de bloqueio. A coleta
// de syslog continua gravando (os logs do provedor não se perdem enquanto a situação é resolvida).
//
// Configuração (/etc/quasarlogs/quasarlogs.env, gravada pelo instalar.sh/atualizar.sh a partir do que a
// Central manda na instalação: NQ_LICENSE_KEY, NQ_CENTRAL_URL, NQ_PUBLIC_KEY):
//
//	QL_LICENSE_KEY     chave de licença do servidor (Central → servidor → Chave de licença)
//	QL_CENTRAL_URL     endereço da Central NQ
//	QL_CENTRAL_PUBKEY  chave pública Ed25519 da Central (base64; também em GET {central}/agent/v1/pubkey)
//	-ldflags -X …/license.Enforce=true   pacote oficial (scripts/build-release.sh): sem chave = bloqueado.
//	                                      Sem Enforce (desenvolvimento) e sem chave, a licença fica desligada.
package license

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/system"
)

// Preenchido por -ldflags -X no pacote oficial.
var Enforce = ""

// Project é o nome do projeto na Central (tela Projetos). A Central compara sem maiúsculas nem espaços.
const Project = "QuasarLogs"

const (
	checkPath = "/agent/v1/check"
	grace     = "72 horas"
)

// Payload é o que a Central assina (agentProjectPayload na Central).
type Payload struct {
	KeyID        string `json:"key_id"`
	Nonce        string `json:"nonce"`
	Project      string `json:"project"`
	InstanceUUID string `json:"instance_uuid"`
	InstanceName string `json:"instance_name"`
	CustomerName string `json:"customer_name"`
	PlanName     string `json:"plan_name"`
	Status       string `json:"status"`
	Reason       string `json:"reason"`
	Notice       string `json:"notice"`
	IssuedAt     int64  `json:"issued_at"`
	ValidUntil   int64  `json:"valid_until"`
	CheckEvery   int    `json:"check_every"`
	// A Central pediu o backup de configuração (backup agendado ou «Fazer backup agora»).
	ConfigBackupRequested bool `json:"config_backup_requested,omitempty"`
}

type signed struct {
	Payload string `json:"payload"`
	Sig     string `json:"sig"`
}

// Status é o que a interface mostra (GET /api/v1/license/status).
type Status struct {
	Enabled      bool       `json:"enabled"`
	Allowed      bool       `json:"allowed"`
	Reason       string     `json:"reason,omitempty"`
	Notice       string     `json:"notice,omitempty"`
	CustomerName string     `json:"customer_name,omitempty"`
	PlanName     string     `json:"plan_name,omitempty"`
	InstanceName string     `json:"instance_name,omitempty"`
	CentralURL   string     `json:"central_url,omitempty"`
	KeyID        string     `json:"key_id,omitempty"`
	ValidUntil   *time.Time `json:"valid_until,omitempty"`
	LastCheckAt  *time.Time `json:"last_check_at,omitempty"`
	LastOKAt     *time.Time `json:"last_ok_at,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
}

type Manager struct {
	dataDir, version string
	key, keyID, url  string
	pub              ed25519.PublicKey
	enabled          bool
	fatal            string
	client           *http.Client

	mu        sync.RWMutex
	cur       *Payload
	lastCheck time.Time
	lastOK    time.Time
	lastErr   string
	checkMu   sync.Mutex

	// backup de configuração para a Central (SetConfigBackup): estado enviado no check-in e pedido da Central
	backupState   func() any
	backupRequest func()
}

// SetConfigBackup liga o backup de configuração: state vai no check-in ("config_backup", diz à Central que este
// QuasarLogs sabe enviar backup) e onRequest é chamado quando a Central pede um backup.
func (m *Manager) SetConfigBackup(state func() any, onRequest func()) {
	m.mu.Lock()
	m.backupState, m.backupRequest = state, onRequest
	m.mu.Unlock()
}

// Ready: licença ligada e configurada (há chave, Central e chave pública) — dá para falar com a Central.
func (m *Manager) Ready() bool { return m != nil && m.enabled && m.fatal == "" }

// New lê a configuração do ambiente. dataDir guarda install-id e license-state.json.
func New(dataDir, version string) *Manager {
	m := &Manager{dataDir: dataDir, version: version, client: &http.Client{Timeout: 20 * time.Second}}
	enforce := strings.EqualFold(strings.TrimSpace(Enforce), "true")
	m.key = strings.TrimSpace(os.Getenv("QL_LICENSE_KEY"))
	m.url = normalizeURL(os.Getenv("QL_CENTRAL_URL"))
	m.enabled = enforce || m.key != ""
	if !m.enabled {
		log.Printf("licença: desligada (pacote de desenvolvimento e sem QL_LICENSE_KEY)")
		return m
	}
	switch {
	case len(m.key) != 32:
		m.fatal = "Chave de licença ausente ou inválida. Instale ou atualize o Quasar Logs pela Central NQ (ela grava a chave), ou defina QL_LICENSE_KEY em /etc/quasarlogs/quasarlogs.env."
	case m.url == "":
		m.fatal = "Endereço da Central NQ não configurado (QL_CENTRAL_URL em /etc/quasarlogs/quasarlogs.env)."
	default:
		pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("QL_CENTRAL_PUBKEY")))
		if err != nil || len(pub) != ed25519.PublicKeySize {
			m.fatal = "Chave pública da Central NQ ausente ou inválida (QL_CENTRAL_PUBKEY em /etc/quasarlogs/quasarlogs.env)."
		} else {
			m.pub = pub
		}
	}
	h := sha256.Sum256([]byte(m.key))
	m.keyID = hex.EncodeToString(h[:])[:16]
	if m.fatal == "" {
		m.loadCache()
	}
	return m
}

func normalizeURL(u string) string {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if u == "" {
		return ""
	}
	if l := strings.ToLower(u); !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") {
		u = "https://" + strings.TrimLeft(u, "/")
	}
	return u
}

// Start faz o primeiro check-in (até 15 s) e mantém o ciclo (5 min; 1 min enquanto falhar).
func (m *Manager) Start(ctx context.Context) {
	if !m.enabled || m.fatal != "" {
		if m.fatal != "" {
			log.Printf("licença: %s", m.fatal)
		}
		return
	}
	first, cancel := context.WithTimeout(ctx, 15*time.Second)
	m.CheckNow(first)
	cancel()
	go func() {
		for {
			every := 300
			m.mu.RLock()
			if m.cur != nil && m.cur.CheckEvery >= 60 && m.cur.CheckEvery <= 3600 {
				every = m.cur.CheckEvery
			}
			failing := m.lastErr != ""
			m.mu.RUnlock()
			wait := time.Duration(every) * time.Second
			if failing {
				wait = time.Minute
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			c, cancel := context.WithTimeout(ctx, 30*time.Second)
			m.CheckNow(c)
			cancel()
		}
	}()
}

// CheckNow faz um check-in agora (botão «Verificar novamente»).
// SinceLastCheck diz há quanto tempo foi o último check-in (muito tempo se nunca houve).
func (m *Manager) SinceLastCheck() time.Duration {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.lastCheck.IsZero() {
		return time.Hour
	}
	return time.Since(m.lastCheck)
}

func (m *Manager) CheckNow(ctx context.Context) {
	if !m.enabled || m.fatal != "" {
		return
	}
	// já há um check-in em andamento: não empilha outro (vale o resultado dele)
	if !m.checkMu.TryLock() {
		return
	}
	defer m.checkMu.Unlock()
	p, err := m.check(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil && p.ConfigBackupRequested && m.backupRequest != nil {
		go m.backupRequest()
	}
	m.lastCheck = time.Now()
	if err != nil {
		m.lastErr = err.Error()
		log.Printf("licença: check-in na Central falhou (vale a última resposta válida, se houver): %v", err)
		return
	}
	m.lastErr = ""
	m.lastOK = m.lastCheck
	prev := m.cur != nil && m.cur.Status == "active"
	m.cur = p
	if p.Status != "active" {
		log.Printf("licença: BLOQUEADA pela Central: %s", p.Reason)
	} else if !prev {
		log.Printf("licença: liberada (cliente %s, servidor %s)", p.CustomerName, p.InstanceName)
	}
}

func (m *Manager) check(ctx context.Context) (*Payload, error) {
	in := map[string]any{
		"project":    Project,
		"install_id": m.installID(),
		"hostname":   hostname(),
		"version":    m.version,
		"hw":         collectHW(m.dataDir),
	}
	m.mu.RLock()
	stateFn := m.backupState
	m.mu.RUnlock()
	if stateFn != nil {
		in["config_backup"] = stateFn()
	}
	body, _ := json.Marshal(in)
	nb := make([]byte, 16)
	_, _ = rand.Read(nb)
	nonce := hex.EncodeToString(nb)
	ts := fmt.Sprint(time.Now().Unix())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url+checkPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-NQ-Key-Id", m.keyID)
	req.Header.Set("X-NQ-Timestamp", ts)
	req.Header.Set("X-NQ-Nonce", nonce)
	req.Header.Set("X-NQ-Signature", RequestSignature(m.key, http.MethodPost, checkPath, ts, nonce, body))
	res, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Central NQ inacessível: %w", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	if res.StatusCode != 200 {
		var e struct{ Error string }
		_ = json.Unmarshal(raw, &e)
		return nil, fmt.Errorf("Central respondeu %d: %s", res.StatusCode, e.Error)
	}
	var sr signed
	if err := json.Unmarshal(raw, &sr); err != nil {
		return nil, errors.New("resposta da Central inválida")
	}
	p, err := m.verify(sr)
	if err != nil {
		return nil, err
	}
	if p.Nonce != nonce {
		return nil, errors.New("resposta da Central não corresponde ao pedido (nonce)")
	}
	m.saveCache(raw)
	return p, nil
}

func (m *Manager) verify(sr signed) (*Payload, error) {
	pb, err1 := base64.StdEncoding.DecodeString(sr.Payload)
	sig, err2 := base64.StdEncoding.DecodeString(sr.Sig)
	if err1 != nil || err2 != nil || !ed25519.Verify(m.pub, pb, sig) {
		return nil, errors.New("assinatura da licença inválida")
	}
	var p Payload
	if err := json.Unmarshal(pb, &p); err != nil {
		return nil, errors.New("licença ilegível")
	}
	if p.KeyID != m.keyID {
		return nil, errors.New("licença emitida para outra chave")
	}
	if !strings.EqualFold(strings.ReplaceAll(p.Project, " ", ""), Project) {
		return nil, errors.New("licença emitida para outro projeto")
	}
	return &p, nil
}

// RequestSignature = hex(HMAC-SHA256(chave, MÉTODO\nCAMINHO\nTIMESTAMP\nNONCE\nhex(sha256(corpo)))) — igual à Central.
func RequestSignature(key, method, path, ts, nonce string, body []byte) string {
	bh := sha256.Sum256(body)
	mac := hmac.New(sha256.New, []byte(key))
	fmt.Fprintf(mac, "%s\n%s\n%s\n%s\n%s", strings.ToUpper(method), path, ts, nonce, hex.EncodeToString(bh[:]))
	return hex.EncodeToString(mac.Sum(nil))
}

func (m *Manager) cachePath() string { return filepath.Join(m.dataDir, "license-state.json") }

func (m *Manager) saveCache(raw []byte) {
	_ = os.MkdirAll(m.dataDir, 0o750)
	_ = os.WriteFile(m.cachePath(), raw, 0o600)
}

func (m *Manager) loadCache() {
	raw, err := os.ReadFile(m.cachePath())
	if err != nil {
		return
	}
	var sr signed
	if json.Unmarshal(raw, &sr) != nil {
		return
	}
	if p, err := m.verify(sr); err == nil {
		m.cur = p
	}
}

// installID identifica esta instalação (vínculo de máquina na Central). Fica na pasta de dados.
func (m *Manager) installID() string {
	path := filepath.Join(m.dataDir, "install-id")
	if b, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(b))) >= 16 {
		return strings.TrimSpace(string(b))
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	_ = os.MkdirAll(m.dataDir, 0o750)
	_ = os.WriteFile(path, []byte(id), 0o600)
	return id
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

// Status devolve a decisão atual.
func (m *Manager) Status() Status {
	if m == nil || !m.enabled {
		return Status{Enabled: false, Allowed: true}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := Status{Enabled: true, LastError: m.lastErr, CentralURL: m.url, KeyID: m.keyID}
	if !m.lastCheck.IsZero() {
		t := m.lastCheck
		st.LastCheckAt = &t
	}
	if !m.lastOK.IsZero() {
		t := m.lastOK
		st.LastOKAt = &t
	}
	if m.fatal != "" {
		st.Reason = m.fatal
		return st
	}
	p := m.cur
	if p == nil {
		st.Reason = "Não foi possível validar a licença com a Central NQ. Verifique se este servidor alcança a Central."
		if m.lastErr != "" {
			st.Reason += " (" + m.lastErr + ")"
		}
		return st
	}
	vu := time.Unix(p.ValidUntil, 0)
	st.ValidUntil = &vu
	st.CustomerName, st.PlanName, st.InstanceName, st.Notice = p.CustomerName, p.PlanName, p.InstanceName, p.Notice
	switch {
	case p.Status != "active":
		st.Reason = p.Reason
		if st.Reason == "" {
			st.Reason = "Acesso suspenso."
		}
	case time.Now().After(vu):
		st.Reason = "Licença expirada: este servidor está sem contato com a Central NQ há mais de " + grace + "."
	default:
		st.Allowed = true
	}
	return st
}

// Allowed: atalho para os middlewares.
func (m *Manager) Allowed() bool { return m.Status().Allowed }

type hwInfo struct {
	CPUModel   string `json:"cpu_model"`
	CPUThreads int    `json:"cpu_threads"`
	MemTotal   int64  `json:"mem_total_bytes"`
	DiskTotal  int64  `json:"disk_total_bytes"`
	DiskFree   int64  `json:"disk_free_bytes"`
	OS         string `json:"os"`
	Kernel     string `json:"kernel"`
	Arch       string `json:"arch"`
}

func collectHW(dataDir string) hwInfo {
	h := hwInfo{CPUThreads: runtime.NumCPU(), OS: runtime.GOOS, Arch: runtime.GOARCH}
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "model name") {
				if i := strings.IndexByte(l, ':'); i > 0 {
					h.CPUModel = strings.TrimSpace(l[i+1:])
				}
				break
			}
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "MemTotal:") {
				var kb int64
				fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(l, "MemTotal:")), "%d", &kb)
				h.MemTotal = kb * 1024
				break
			}
		}
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		h.Kernel = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "PRETTY_NAME=") {
				h.OS = strings.Trim(strings.TrimPrefix(l, "PRETTY_NAME="), `"`)
			}
		}
	}
	h.DiskTotal, h.DiskFree = diskUsage(dataDir)
	return h
}

func diskUsage(path string) (int64, int64) {
	t, f, err := system.Disk(path)
	if err != nil {
		return 0, 0
	}
	return int64(t), int64(f)
}
