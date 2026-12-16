package store

import "testing"

func TestKindFromNetQuasar(t *testing.T) {
	cases := []struct{ cat, brand, model, want string }{
		{"OLT", "Huawei", "MA5800", "olt"},
		{"Mikrotik", "", "", "mikrotik"},
		{"Concentrador", "Mikrotik", "CCR2216", "mikrotik"},
		{"Concentrador", "Huawei", "NE8000", "roteador"},
		{"Switch", "Datacom", "", "switch"},
		{"Máquina Virtual", "", "", "servidor"},
		{"Servidor", "", "", "servidor"},
		{"Appliance", "", "", "appliance"},
		{"Firewall", "", "", "appliance"},
		{"Outros", "Hillstone", "SG-6000", "appliance"},
		{"Rádio", "Ubiquiti", "AF5XHD", "outro"},
		{"Energia", "", "", "outro"},
		{"Gerador", "Stemac", "G-500", "outro"},
	}
	for _, c := range cases {
		if got := KindFromNetQuasar(c.cat, c.brand, c.model); got != c.want {
			t.Errorf("%s/%s %s = %s, quer %s", c.cat, c.brand, c.model, got, c.want)
		}
	}
}

func TestNQDeviceToSync(t *testing.T) {
	ip := "10.0.0.1/32"
	d := NQDevice{ID: "x", Description: " CGN ", Category: "Outros", IP: &ip, OperationalMode: "ATIVO"}
	d.ExtraIPs = append(d.ExtraIPs, struct {
		IP string `json:"ip"`
	}{IP: "192.168.1.1"})
	s := d.ToSync()
	if s.IPv4 != "10.0.0.1" || s.Status != "active" || s.Name != "CGN" || len(s.ExtraIPs) != 1 {
		t.Fatalf("%+v", s)
	}
	d.OperationalMode = "Manutenção"
	if d.ToSync().Status != "inactive" {
		t.Fatal("manutenção deveria desativar")
	}
}
