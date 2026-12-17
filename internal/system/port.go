package system

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Troca da porta da interface web pela tela de Configurações.
//
// O helper grava a porta nova em /etc/quasarlogs/quasarlogs.env, agenda o desfazer automático
// e reinicia o serviço. Como o processo reinicia, a troca pendente fica num arquivo da pasta de
// dados (port-pending.json): o processo novo lê o arquivo e aceita a confirmação feita pelo
// endereço com a porta nova. Sem confirmação no prazo, o timer do helper volta a porta antiga.

// PendingPort é a troca de porta aguardando confirmação.
type PendingPort struct {
	Token     string    `json:"token"`
	OldPort   int       `json:"old_port"`
	NewPort   int       `json:"new_port"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PortState é o que a tela mostra.
type PortState struct {
	Port     int          `json:"port"`
	CanApply bool         `json:"can_apply"`
	Pending  *PendingView `json:"pending,omitempty"`
}

// PendingView é a troca pendente sem o código de confirmação.
type PendingView struct {
	OldPort   int       `json:"old_port"`
	NewPort   int       `json:"new_port"`
	ExpiresAt time.Time `json:"expires_at"`
}

const portRollbackSeconds = 120

// portas que o próprio sistema usa
var reservedPorts = map[int]string{514: "syslog", 10514: "entrada interna do rsyslog", 5432: "banco de dados"}

var portMu sync.Mutex

func (s *System) portFile() string { return filepath.Join(s.DataDir, "port-pending.json") }

// ValidatePort confere a porta pedida.
func ValidatePort(p, current int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("porta inválida: use um número de 1 a 65535")
	}
	if why, ok := reservedPorts[p]; ok {
		return fmt.Errorf("a porta %d é usada pelo próprio sistema (%s)", p, why)
	}
	if p == current {
		return fmt.Errorf("a interface já está na porta %d", p)
	}
	return nil
}

func (s *System) readPendingPort() *PendingPort {
	b, err := os.ReadFile(s.portFile())
	if err != nil {
		return nil
	}
	var p PendingPort
	if json.Unmarshal(b, &p) != nil || p.Token == "" {
		os.Remove(s.portFile())
		return nil
	}
	// prazo vencido: o helper já voltou a porta antiga (ou a troca foi abandonada)
	if time.Now().After(p.ExpiresAt) {
		os.Remove(s.portFile())
		return nil
	}
	return &p
}

// ReadPort devolve a porta atual e a troca pendente, se houver.
func (s *System) ReadPort(current int) PortState {
	portMu.Lock()
	defer portMu.Unlock()
	st := PortState{Port: current, CanApply: s.HelperAvailable()}
	if p := s.readPendingPort(); p != nil {
		st.Pending = &PendingView{OldPort: p.OldPort, NewPort: p.NewPort, ExpiresAt: p.ExpiresAt}
	}
	return st
}

// ApplyPort grava a troca pendente e pede ao helper para trocar a porta e reiniciar o serviço.
// Devolve o código que precisa ser confirmado pelo endereço com a porta nova.
func (s *System) ApplyPort(ctx context.Context, newPort, current int) (*PendingPort, error) {
	if err := ValidatePort(newPort, current); err != nil {
		return nil, err
	}
	if !s.HelperAvailable() {
		return nil, ErrUnavailable
	}
	portMu.Lock()
	defer portMu.Unlock()
	if p := s.readPendingPort(); p != nil {
		return nil, fmt.Errorf("já há uma troca de porta em andamento (para %d): confirme ou espere ela ser desfeita", p.NewPort)
	}
	tok := make([]byte, 16)
	rand.Read(tok)
	p := &PendingPort{Token: hex.EncodeToString(tok), OldPort: current, NewPort: newPort,
		ExpiresAt: time.Now().Add(portRollbackSeconds * time.Second)}
	b, _ := json.Marshal(p)
	if err := os.MkdirAll(s.DataDir, 0o750); err != nil {
		return nil, err
	}
	if err := os.WriteFile(s.portFile(), b, 0o600); err != nil {
		return nil, fmt.Errorf("não consegui gravar a troca pendente: %w", err)
	}
	if _, err := s.runHelper(ctx, "port-apply", strconv.Itoa(newPort), strconv.Itoa(portRollbackSeconds)); err != nil {
		os.Remove(s.portFile())
		return nil, err
	}
	return p, nil
}

// ConfirmPort cancela o desfazer automático. Só vale no processo que já está na porta nova.
func (s *System) ConfirmPort(ctx context.Context, token string, current int) error {
	portMu.Lock()
	defer portMu.Unlock()
	p := s.readPendingPort()
	if p == nil || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(p.Token)) != 1 {
		return fmt.Errorf("não há troca de porta pendente com esse código (o prazo pode ter acabado e a porta anterior voltado)")
	}
	if p.NewPort != current {
		return fmt.Errorf("o serviço ainda não reiniciou na porta %d; aguarde alguns segundos e tente de novo", p.NewPort)
	}
	if _, err := s.runHelper(ctx, "port-confirm"); err != nil {
		return err
	}
	os.Remove(s.portFile())
	return nil
}
