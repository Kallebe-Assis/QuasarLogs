// Package nat agrupa os logs de tradução NAT (CGNAT) antes de gravar.
//
// O Hillstone manda duas linhas por conexão:
//
//	NAT444:sessionbasedA [6 100.64.16.198 - 45.235.86.140 33904 26866 - 20.157.85.5 80]
//	HillstoneNetworks#Traffic@FLOW: NAT: ... 100.64.16.198:33904->20.157.85.5:80(TCP), snat to 45.235.86.140:26866, ...
//
// A ~2 mil linhas por segundo isso lota o disco. Aqui as duas viram o mesmo evento (a segunda é descartada por ser
// repetida) e os eventos de cada (equipamento, IP privado, IP público) são somados em memória durante alguns
// minutos e gravados como uma linha só, com a lista das portas públicas. Os logs de bloco de portas
// (NAT444:userbased), Event e Threat não passam por aqui: continuam na tabela de logs como antes.
package nat

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Event é uma tradução de uma conexão.
type Event struct {
	Proto    string
	Private  netip.Addr
	Public   netip.Addr
	PrivPort int
	PubPort  int
}

var (
	reNAT444 = regexp.MustCompile(`NAT444:sessionbased[A-Za-z]*\s*\[(\d+)\s+(\S+)\s+-\s+(\S+)\s+(\d+)\s+(\d+)\s+-\s+\S+\s+\d+\s*\]`)
	reFlow   = regexp.MustCompile(`Traffic@FLOW:\s*NAT:.*?\s(\d{1,3}(?:\.\d{1,3}){3}):(\d+)->\S+?:\d+\(([^)]*)\),\s*snat to (\d{1,3}(?:\.\d{1,3}){3}):(\d+)`)
)

var protoNum = map[string]string{"1": "ICMP", "6": "TCP", "17": "UDP", "47": "GRE", "50": "ESP", "58": "ICMPv6", "132": "SCTP"}

// Parse reconhece as linhas de tradução por conexão. ok=false para qualquer outra mensagem.
func Parse(msg string) (Event, bool) {
	switch {
	case strings.Contains(msg, "NAT444:sessionbased"):
		m := reNAT444.FindStringSubmatch(msg)
		if m == nil {
			return Event{}, false
		}
		p := protoNum[m[1]]
		if p == "" {
			p = m[1]
		}
		return build(p, m[2], m[3], m[4], m[5])
	case strings.Contains(msg, "Traffic@FLOW") && strings.Contains(msg, "snat to"):
		m := reFlow.FindStringSubmatch(msg)
		if m == nil {
			return Event{}, false
		}
		p := strings.ToUpper(strings.TrimSpace(m[3]))
		if i := strings.IndexAny(p, ": "); i > 0 {
			p = p[:i] // «ICMP: ECHO_REQUEST» → ICMP
		}
		return build(p, m[1], m[4], m[2], m[5])
	}
	return Event{}, false
}

func build(proto, priv, pub, privPort, pubPort string) (Event, bool) {
	a, err1 := netip.ParseAddr(priv)
	b, err2 := netip.ParseAddr(pub)
	pp, err3 := strconv.Atoi(privPort)
	qp, err4 := strconv.Atoi(pubPort)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || qp < 0 || qp > 65535 || pp < 0 || pp > 65535 {
		return Event{}, false
	}
	return Event{Proto: proto, Private: a.Unmap(), Public: b.Unmap(), PrivPort: pp, PubPort: qp}, true
}
