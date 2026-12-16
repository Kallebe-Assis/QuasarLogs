package nat

import (
	"context"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// linhas reais do Hillstone CGN-G2-01 (como chegam no campo msg do rsyslog)
const (
	lineNAT   = `1 2026 Dec 16 17:32:28 CGN-G2-01 - - NAT444:sessionbasedA [6 100.64.16.198 - 45.235.86.140 33904 26866 - 20.157.85.5 80]#012`
	lineFlow  = `4608362f HillstoneNetworks#Traffic@FLOW: NAT: in-if aggregate1.998, out-if aggregate1.999, src-zone trust, dst-zone untrust, 100.64.16.198:33904->20.157.85.5:80(TCP), snat to 45.235.86.140:26866, vr trust-vr, user -@UNKNOWN, host -, rule 3, user-mac 0000.0000.0000`
	lineICMP  = `4608362f HillstoneNetworks#Traffic@FLOW: NAT: in-if aggregate1.998, out-if aggregate1.999, src-zone trust, dst-zone untrust, 100.64.25.163:2265->98.98.32.214:0(ICMP: ECHO_REQUEST), snat to 45.235.87.154:14721, vr trust-vr, user -@UNKNOWN, host -, rule 4, user-mac 0000.0000.0000`
	lineUDP   = `1 2026 Dec 16 17:32:28 CGN-G2-01 - - NAT444:sessionbasedA [17 100.64.8.175 - 45.235.85.138 38971 62961 - 31.13.91.174 443]#012`
	lineICMPn = `1 2026 Dec 16 17:32:28 CGN-G2-01 - - NAT444:sessionbasedA [1 100.64.25.163 - 45.235.87.154 2265 14721 - 98.98.32.214 0]#012`
	linePBA   = `1 2026 Dec 16 10:00:00 CGN-G2-01 - - NAT444:userbasedA [0 100.64.17.80 - 45.235.86.149 4032 8063]`
	lineEvt   = `HillstoneNetworks#Event@NET: Interface aggregate1 link down`
)

func TestParse(t *testing.T) {
	cases := []struct {
		msg   string
		ok    bool
		proto string
		priv  string
		pub   string
		pport int
		qport int
	}{
		{lineNAT, true, "TCP", "100.64.16.198", "45.235.86.140", 33904, 26866},
		{lineFlow, true, "TCP", "100.64.16.198", "45.235.86.140", 33904, 26866},
		{lineICMP, true, "ICMP", "100.64.25.163", "45.235.87.154", 2265, 14721},
		{lineICMPn, true, "ICMP", "100.64.25.163", "45.235.87.154", 2265, 14721},
		{lineUDP, true, "UDP", "100.64.8.175", "45.235.85.138", 38971, 62961},
		{linePBA, false, "", "", "", 0, 0},
		{lineEvt, false, "", "", "", 0, 0},
	}
	for _, c := range cases {
		ev, ok := Parse(c.msg)
		if ok != c.ok {
			t.Fatalf("%q: ok=%v", c.msg, ok)
		}
		if !ok {
			continue
		}
		if ev.Proto != c.proto || ev.Private.String() != c.priv || ev.Public.String() != c.pub || ev.PrivPort != c.pport || ev.PubPort != c.qport {
			t.Fatalf("%q: %+v", c.msg, ev)
		}
	}
}

func TestAggregateMemory(t *testing.T) {
	a := New(nil, t.TempDir(), nil)
	src := netip.MustParseAddr("192.168.1.1")
	t0 := time.Date(2026, 12, 16, 17, 32, 28, 0, time.UTC)
	for i, m := range []string{lineNAT, lineFlow, lineUDP, lineEvt, linePBA} {
		got := a.Handle(7, src, t0.Add(time.Duration(i)*time.Second), m)
		want := i < 3
		if got != want {
			t.Fatalf("linha %d: handled=%v", i, got)
		}
	}
	if n := len(a.groups); n != 2 { // (100.64.16.198→.140) e (100.64.8.175→.138)
		t.Fatalf("grupos=%d", n)
	}
	if rows := a.collect(t0.Add(4*time.Minute), false); len(rows) != 0 {
		t.Fatalf("antes da janela não deveria gravar: %d", len(rows))
	}
	rows := a.collect(t0.Add(6*time.Minute), false)
	if len(rows) != 2 {
		t.Fatalf("depois da janela: %d", len(rows))
	}
	for _, r := range rows {
		if r.Private.String() == "100.64.16.198" {
			if len(r.Ports) != 1 || r.Ports[0] != 26866 || r.Hits != 2 || r.Protocols != "TCP" || !r.Last.After(r.First) {
				t.Fatalf("linha duplicada não foi juntada: %+v", r)
			}
		}
	}
	a.Configure(ModeRaw, 5)
	if a.Handle(7, src, t0, lineNAT) {
		t.Fatal("modo raw deveria deixar a linha ir para os logs")
	}
	a.Configure(ModeAggregate, 5)
	a.SetPaused(true, "teste")
	if !a.Handle(7, src, t0, lineNAT) || a.Stats().Discarded != 1 || len(a.groups) != 0 {
		t.Fatal("pausado deveria descartar")
	}
}

// Integração com PostgreSQL: QL_TEST_PG_DSN=postgres://... go test ./internal/nat/
func TestWriteAndSchema(t *testing.T) {
	dsn := os.Getenv("QL_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("QL_TEST_PG_DSN não definido")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var exists bool
	pool.QueryRow(ctx, `SELECT to_regclass('nat_sessions') IS NOT NULL`).Scan(&exists)
	if !exists {
		t.Skip("rode as migrações antes (tabela nat_sessions)")
	}
	a := New(pool, t.TempDir(), nil)
	src := netip.MustParseAddr("192.168.1.1")
	now := time.Now().UTC()
	a.Handle(0, src, now, lineNAT)
	a.Handle(0, src, now, lineFlow)
	if err := a.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var ports []int32
	var hits int
	if err := pool.QueryRow(ctx, `SELECT ports, hits FROM nat_sessions WHERE public_ip='45.235.86.140' AND ports @> ARRAY[26866] ORDER BY id DESC LIMIT 1`).Scan(&ports, &hits); err != nil {
		t.Fatal(err)
	}
	if len(ports) != 1 || hits != 2 {
		t.Fatalf("ports=%v hits=%d", ports, hits)
	}
}
