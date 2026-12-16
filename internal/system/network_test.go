package system

import (
	"strings"
	"testing"
)

func TestMergeInterfacesMantemOutrasPlacas(t *testing.T) {
	cur := `auto lo
iface lo inet loopback

auto eth0 eth1
iface eth0 inet static
	address 10.0.0.5/24
	gateway 10.0.0.1

iface eth0 inet6 auto

iface eth1 inet static
	address 192.168.9.2/24

source /etc/network/interfaces.d/*
`
	r := NetworkRequest{Iface: "eth0", Mode: "static", Address: "10.0.0.9/24", Gateway: "10.0.0.1"}
	out := mergeInterfaces(cur, r)
	for _, want := range []string{"iface eth1 inet static", "address 192.168.9.2/24", "iface eth0 inet6 auto", "source /etc/network/interfaces.d/*", "auto eth1", "address 10.0.0.9/24", "iface lo inet loopback"} {
		if !strings.Contains(out, want) {
			t.Errorf("faltou %q em:\n%s", want, out)
		}
	}
	if strings.Contains(out, "10.0.0.5") {
		t.Errorf("endereço antigo continuou:\n%s", out)
	}
	if strings.Count(out, "iface eth0 inet ") != 1 || strings.Count(out, "auto eth0") != 1 {
		t.Errorf("bloco duplicado:\n%s", out)
	}
	// aplicar de novo não pode duplicar nada
	out2 := mergeInterfaces(out, NetworkRequest{Iface: "eth0", Mode: "dhcp"})
	if strings.Count(out2, "iface eth0 inet ") != 1 || strings.Count(out2, "# Quasar Logs:") != 1 || strings.Count(out2, "Gerado pelo") != 1 || strings.Contains(out2, "10.0.0.9") {
		t.Errorf("reaplicação errada:\n%s", out2)
	}
	if !strings.Contains(out2, "iface eth1 inet static") {
		t.Errorf("eth1 sumiu:\n%s", out2)
	}
}
