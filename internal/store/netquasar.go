package store

import (
	"strings"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
	"unicode"
)

// NQDevice é o objeto "device" do webhook nativo do NetQuasar e do GET /api/v1/devices/export.json
// (docs/WEBHOOK-EQUIPAMENTOS.md do NetQuasar, seção 6). Só os campos que o Quasar Logs usa.
type NQDevice struct {
	ID              string  `json:"id"`
	Description     string  `json:"description"`
	Category        string  `json:"category"`
	IP              *string `json:"ip"`
	Brand           *string `json:"brand"`
	Model           *string `json:"model"`
	OperationalMode string  `json:"operational_mode"`
	Pop             *struct {
		Name string `json:"name"`
	} `json:"pop"`
	Locality *struct {
		Name string `json:"name"`
	} `json:"locality"`
	ExtraIPs []struct {
		IP string `json:"ip"`
	} `json:"extra_ips"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// ToSync converte para o formato interno da sincronização.
//
//   - status: só operational_mode «Ativo» fica ativo (Inativo, Manutenção, Reserva saem da whitelist).
//   - type: pela categoria do NetQuasar (e pela marca, para firewalls/CGNAT), ver KindFromNetQuasar.
//   - descrição: «POP · Localidade».
func (d NQDevice) ToSync() SyncDevice {
	brand, model := str(d.Brand), str(d.Model)
	vendor := strings.TrimSpace(brand + " " + model)
	desc := []string{}
	if d.Pop != nil && strings.TrimSpace(d.Pop.Name) != "" {
		desc = append(desc, "POP "+strings.TrimSpace(d.Pop.Name))
	}
	if d.Locality != nil && strings.TrimSpace(d.Locality.Name) != "" {
		desc = append(desc, strings.TrimSpace(d.Locality.Name))
	}
	status := "inactive"
	if fold(d.OperationalMode) == "ativo" {
		status = "active"
	}
	ip := str(d.IP)
	if i := strings.IndexByte(ip, '/'); i > 0 { // por garantia: IP com máscara
		ip = ip[:i]
	}
	extras := []string{}
	for _, e := range d.ExtraIPs {
		v := strings.TrimSpace(e.IP)
		if i := strings.IndexByte(v, '/'); i > 0 {
			v = v[:i]
		}
		if v != "" {
			extras = append(extras, v)
		}
	}
	return SyncDevice{
		ExternalID:  strings.TrimSpace(d.ID),
		Name:        strings.TrimSpace(d.Description),
		Description: strings.Join(desc, " · "),
		IPv4:        ip,
		Kind:        KindFromNetQuasar(d.Category, brand, model),
		Vendor:      vendor,
		Status:      status,
		ExtraIPs:    extras,
	}
}

// Marcas de firewall/CGNAT: viram «appliance» seja qual for a categoria no NetQuasar.
var applianceBrands = []string{"hillstone", "fortinet", "fortigate", "pfsense", "opnsense", "sophos", "palo alto",
	"paloalto", "checkpoint", "check point", "sonicwall", "juniper srx", "watchguard"}

// KindFromNetQuasar traduz a categoria do NetQuasar para o tipo do Quasar Logs
// (olt, mikrotik, roteador, switch, servidor, appliance, outro).
//
// Categorias do sistema no NetQuasar: OLT, Mikrotik, Concentrador, Switch, Servidor, Máquina Virtual, Rádio,
// Energia, Outros. Categorias personalizadas são reconhecidas pelo nome (ex.: «Appliance», «Firewall», «CGNAT»).
func KindFromNetQuasar(category, brand, model string) string {
	c := fold(category)
	bm := fold(brand + " " + model)
	for _, b := range applianceBrands {
		if strings.Contains(bm, b) {
			return "appliance"
		}
	}
	switch {
	case c == "olt" || strings.Contains(c, "olt"):
		return "olt"
	case strings.Contains(c, "appliance") || strings.Contains(c, "firewall") || strings.Contains(c, "cgnat") ||
		strings.Contains(c, "cgn") || strings.Contains(c, "utm"):
		return "appliance"
	case c == "mikrotik":
		return "mikrotik"
	case c == "switch" || strings.Contains(c, "switch"):
		return "switch"
	case c == "servidor" || c == "maquina virtual" || strings.Contains(c, "servidor") || c == "vm":
		return "servidor"
	case c == "concentrador" || strings.Contains(c, "roteador") || strings.Contains(c, "router") ||
		strings.Contains(c, "bng") || strings.Contains(c, "borda") || strings.Contains(c, "bgp"):
		if strings.Contains(bm, "mikrotik") {
			return "mikrotik"
		}
		return "roteador"
	}
	if strings.Contains(bm, "mikrotik") {
		return "mikrotik"
	}
	return "outro"
}

// fold: minúsculas sem acento, espaços normalizados.
func fold(s string) string {
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	out, _, err := transform.String(t, s)
	if err != nil {
		out = s
	}
	return strings.Join(strings.Fields(strings.ToLower(out)), " ")
}
