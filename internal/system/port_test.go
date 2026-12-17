package system

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestValidatePort(t *testing.T) {
	cases := []struct {
		p, cur int
		ok     bool
	}{
		{8080, 7070, true}, {80, 7070, true}, {65535, 7070, true},
		{0, 7070, false}, {65536, 7070, false}, {-1, 7070, false},
		{514, 7070, false}, {10514, 7070, false}, {5432, 7070, false},
		{7070, 7070, false},
	}
	for _, c := range cases {
		if err := ValidatePort(c.p, c.cur); (err == nil) != c.ok {
			t.Errorf("ValidatePort(%d, %d) = %v, esperado ok=%v", c.p, c.cur, err, c.ok)
		}
	}
}

func writePending(t *testing.T, s *System, p PendingPort) {
	b, _ := json.Marshal(p)
	if err := os.WriteFile(s.portFile(), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPendingPortLifecycle(t *testing.T) {
	s := &System{DataDir: t.TempDir()}

	if st := s.ReadPort(7070); st.Pending != nil || st.Port != 7070 || st.CanApply {
		t.Fatalf("estado inicial inesperado: %+v", st)
	}

	// pendente e no prazo: aparece, sem o código
	writePending(t, s, PendingPort{Token: "abc", OldPort: 7070, NewPort: 8080, ExpiresAt: time.Now().Add(time.Minute)})
	st := s.ReadPort(8080)
	if st.Pending == nil || st.Pending.NewPort != 8080 || st.Pending.OldPort != 7070 {
		t.Fatalf("pendente não apareceu: %+v", st)
	}

	// confirmação: código errado e processo ainda na porta antiga são recusados
	if err := s.ConfirmPort(context.Background(), "xyz", 8080); err == nil {
		t.Fatal("aceitou código errado")
	}
	if err := s.ConfirmPort(context.Background(), "abc", 7070); err == nil {
		t.Fatal("aceitou confirmação antes do serviço reiniciar na porta nova")
	}
	// sem helper, a confirmação certa falha e mantém o pendente
	if err := s.ConfirmPort(context.Background(), "abc", 8080); err == nil {
		t.Fatal("confirmou sem helper")
	}
	if _, err := os.Stat(s.portFile()); err != nil {
		t.Fatal("pendente sumiu depois de uma confirmação que falhou")
	}

	// outra troca com uma em andamento é recusada (antes mesmo do helper)
	s.Helper = os.Args[0] // qualquer arquivo existente: HelperAvailable = true
	if _, err := s.ApplyPort(context.Background(), 9090, 8080); err == nil {
		t.Fatal("aceitou nova troca com outra em andamento")
	}

	// vencido: some e o arquivo é apagado
	writePending(t, s, PendingPort{Token: "abc", OldPort: 7070, NewPort: 8080, ExpiresAt: time.Now().Add(-time.Second)})
	if st := s.ReadPort(7070); st.Pending != nil {
		t.Fatalf("pendente vencido apareceu: %+v", st)
	}
	if _, err := os.Stat(s.portFile()); !os.IsNotExist(err) {
		t.Fatal("arquivo vencido não foi apagado")
	}

	// arquivo corrompido é descartado
	os.WriteFile(s.portFile(), []byte("{lixo"), 0o600)
	if st := s.ReadPort(7070); st.Pending != nil {
		t.Fatal("arquivo corrompido virou pendente")
	}
}
