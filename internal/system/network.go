package system

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Iface struct {
	Name      string   `json:"name"`
	MAC       string   `json:"mac"`
	Up        bool     `json:"up"`
	Addresses []string `json:"addresses"` // CIDR (IPv4 e IPv6 globais)
}

type NetworkState struct {
	Interfaces      []Iface           `json:"interfaces"`
	Gateway         string            `json:"gateway"`
	GatewayIface    string            `json:"gateway_iface"`
	DNS             []string          `json:"dns"`
	Hostname        string            `json:"hostname"`
	ManagedByQuasar bool              `json:"managed_by_quasar"` // existe a marca .pve-ignore (Proxmox não sobrescreve)
	Modes           map[string]string `json:"modes"`             // iface -> static|dhcp|manual (lido de /etc/network/interfaces)
	Pending         *PendingNetwork   `json:"pending,omitempty"`
	CanApply        bool              `json:"can_apply"`
}

type NetworkRequest struct {
	Iface   string   `json:"iface"`
	Mode    string   `json:"mode"`    // static | dhcp
	Address string   `json:"address"` // CIDR, ex. 10.0.0.50/24
	Gateway string   `json:"gateway"`
	DNS     []string `json:"dns"`
}

type PendingNetwork struct {
	Token      string    `json:"-"`
	NewAddress string    `json:"new_address"`
	ConfirmURL string    `json:"confirm_url"`
	ExpiresAt  time.Time `json:"expires_at"`
	Confirmed  bool      `json:"confirmed"`
}

const rollbackSeconds = 120

var (
	netMu   sync.Mutex
	pending *PendingNetwork
)

var ifaceRe = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,15}$`)

func (s *System) ReadNetwork(ctx context.Context) NetworkState {
	st := NetworkState{Modes: map[string]string{}, CanApply: s.HelperAvailable()}
	st.Hostname, _ = os.Hostname()

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "ip", "-j", "addr", "show").Output(); err == nil {
		var raw []struct {
			Ifname   string   `json:"ifname"`
			Address  string   `json:"address"`
			Flags    []string `json:"flags"`
			AddrInfo []struct {
				Local     string `json:"local"`
				Prefixlen int    `json:"prefixlen"`
				Scope     string `json:"scope"`
			} `json:"addr_info"`
		}
		if json.Unmarshal(out, &raw) == nil {
			for _, r := range raw {
				if r.Ifname == "lo" {
					continue
				}
				i := Iface{Name: r.Ifname, MAC: r.Address, Addresses: []string{}}
				for _, f := range r.Flags {
					if f == "UP" {
						i.Up = true
					}
				}
				for _, a := range r.AddrInfo {
					if a.Scope == "global" {
						i.Addresses = append(i.Addresses, fmt.Sprintf("%s/%d", a.Local, a.Prefixlen))
					}
				}
				st.Interfaces = append(st.Interfaces, i)
			}
		}
	}
	if out, err := exec.CommandContext(ctx, "ip", "-j", "route", "show", "default").Output(); err == nil {
		var raw []struct {
			Gateway string `json:"gateway"`
			Dev     string `json:"dev"`
		}
		if json.Unmarshal(out, &raw) == nil && len(raw) > 0 {
			st.Gateway, st.GatewayIface = raw[0].Gateway, raw[0].Dev
		}
	}
	if b, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 && f[0] == "nameserver" {
				st.DNS = append(st.DNS, f[1])
			}
		}
	}
	if b, err := os.ReadFile("/etc/network/interfaces"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) >= 4 && f[0] == "iface" && f[2] == "inet" {
				st.Modes[f[1]] = f[3]
			}
		}
	}
	if _, err := os.Stat("/etc/network/.pve-ignore.interfaces"); err == nil {
		st.ManagedByQuasar = true
	}
	netMu.Lock()
	if pending != nil && !pending.Confirmed && time.Now().Before(pending.ExpiresAt) {
		p := *pending
		st.Pending = &p
	}
	netMu.Unlock()
	if st.Interfaces == nil {
		st.Interfaces = []Iface{}
	}
	if st.DNS == nil {
		st.DNS = []string{}
	}
	return st
}

// ValidateNetwork confere os campos e devolve o pedido normalizado.
func ValidateNetwork(r NetworkRequest) (NetworkRequest, error) {
	r.Iface = strings.TrimSpace(r.Iface)
	if !ifaceRe.MatchString(r.Iface) {
		return r, fmt.Errorf("interface inválida")
	}
	switch r.Mode {
	case "dhcp":
		r.Address, r.Gateway = "", ""
	case "static":
		p, err := netip.ParsePrefix(strings.TrimSpace(r.Address))
		if err != nil || !p.Addr().Is4() || p.Bits() < 8 || p.Bits() > 32 {
			return r, fmt.Errorf("endereço IPv4 inválido: use o formato 10.0.0.50/24")
		}
		r.Address = p.String()
		gw, err := netip.ParseAddr(strings.TrimSpace(r.Gateway))
		if err != nil || !gw.Is4() {
			return r, fmt.Errorf("gateway inválido")
		}
		if !p.Masked().Contains(gw) {
			return r, fmt.Errorf("o gateway %s não está na rede %s", gw, p.Masked())
		}
		r.Gateway = gw.String()
	default:
		return r, fmt.Errorf("modo deve ser static ou dhcp")
	}
	var dns []string
	for _, d := range r.DNS {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		a, err := netip.ParseAddr(d)
		if err != nil {
			return r, fmt.Errorf("DNS inválido: %s", d)
		}
		dns = append(dns, a.String())
	}
	if len(dns) > 3 {
		return r, fmt.Errorf("no máximo 3 servidores DNS")
	}
	r.DNS = dns
	return r, nil
}

func interfacesFile(r NetworkRequest) string {
	cur, _ := os.ReadFile("/etc/network/interfaces")
	return mergeInterfaces(string(cur), r)
}

// mergeInterfaces troca só o bloco IPv4 da interface escolhida e mantém o resto do arquivo
// (outras placas, IPv6, linhas source, comentários).
func mergeInterfaces(cur string, r NetworkRequest) string {
	topLevel := func(w string) bool {
		switch w {
		case "iface", "auto", "mapping", "source", "source-directory", "rename", "no-auto-down", "no-scripts":
			return true
		}
		return strings.HasPrefix(w, "allow-")
	}
	var out []string
	skipping := false
	for _, line := range strings.Split(strings.ReplaceAll(cur, "\r\n", "\n"), "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && !strings.HasPrefix(f[0], "#") && topLevel(f[0]) {
			skipping = false
			switch {
			case f[0] == "iface" && len(f) >= 3 && f[1] == r.Iface && f[2] == "inet":
				skipping = true // bloco antigo desta interface: sai
				continue
			case f[0] == "auto" || strings.HasPrefix(f[0], "allow-"):
				keep := []string{f[0]}
				for _, n := range f[1:] {
					if n != r.Iface {
						keep = append(keep, n)
					}
				}
				if len(keep) == 1 {
					continue
				}
				line = strings.Join(keep, " ")
			}
		} else if skipping {
			if strings.TrimSpace(line) == "" {
				skipping = false
			} else {
				continue // opções do bloco antigo (address, gateway...)
			}
		}
		if strings.Contains(line, "Gerado pelo Quasar Logs") || strings.Contains(line, ".pve-ignore.interfaces impede") || strings.Contains(line, "bloco abaixo") || strings.HasPrefix(strings.TrimSpace(line), "# Quasar Logs:") {
			continue
		}
		out = append(out, line)
	}
	text := strings.TrimRight(strings.Join(out, "\n"), "\n \t")
	if !strings.Contains(text, "iface lo inet loopback") {
		text = "auto lo\niface lo inet loopback\n\n" + text
	}
	var b strings.Builder
	b.WriteString("# Gerado pelo Quasar Logs (Configurações > Rede). O bloco abaixo de \"Quasar Logs:\" é o da interface configurada.\n")
	b.WriteString("# O arquivo .pve-ignore.interfaces impede o Proxmox de sobrescrever este arquivo.\n")
	b.WriteString(strings.TrimSpace(text))
	fmt.Fprintf(&b, "\n\n# Quasar Logs: %s\nauto %s\n", r.Iface, r.Iface)
	if r.Mode == "dhcp" {
		fmt.Fprintf(&b, "iface %s inet dhcp\n", r.Iface)
	} else {
		fmt.Fprintf(&b, "iface %s inet static\n\taddress %s\n\tgateway %s\n", r.Iface, r.Address, r.Gateway)
	}
	return b.String()
}

func resolvFile(dns []string) string {
	var b strings.Builder
	b.WriteString("# Gerado pelo Quasar Logs (Configurações > Rede).\n")
	for _, d := range dns {
		fmt.Fprintf(&b, "nameserver %s\n", d)
	}
	return b.String()
}

// ApplyNetwork grava a rede nova e agenda o desfazer automático em 2 minutos.
// Devolve o token que precisa ser confirmado a partir do endereço novo.
func (s *System) ApplyNetwork(ctx context.Context, r NetworkRequest, httpPort string, scheme string) (*PendingNetwork, error) {
	ifPath, err := s.stage("interfaces", interfacesFile(r))
	if err != nil {
		return nil, err
	}
	resolv := ""
	if len(r.DNS) > 0 {
		if resolv, err = s.stage("resolv.conf", resolvFile(r.DNS)); err != nil {
			return nil, err
		}
	} else {
		resolv = "-"
	}
	tok := make([]byte, 16)
	rand.Read(tok)
	p := &PendingNetwork{Token: hex.EncodeToString(tok), ExpiresAt: time.Now().Add(rollbackSeconds * time.Second)}
	if r.Mode == "static" {
		ip, _, _ := strings.Cut(r.Address, "/")
		p.NewAddress = ip
		host := ip
		if httpPort != "" && httpPort != "80" && !(scheme == "https" && httpPort == "443") {
			host += ":" + httpPort
		}
		p.ConfirmURL = fmt.Sprintf("%s://%s/confirmar-rede?token=%s", scheme, host, p.Token)
	}
	if _, err := s.runHelper(ctx, "net-apply", r.Iface, ifPath, resolv, strconv.Itoa(rollbackSeconds)); err != nil {
		return nil, err
	}
	netMu.Lock()
	pending = p
	netMu.Unlock()
	return p, nil
}

// ConfirmNetwork cancela o desfazer automático.
func (s *System) ConfirmNetwork(ctx context.Context, token string) error {
	netMu.Lock()
	p := pending
	if p == nil || p.Confirmed || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(p.Token)) != 1 {
		netMu.Unlock()
		return fmt.Errorf("não há alteração de rede pendente com esse código")
	}
	if time.Now().After(p.ExpiresAt) {
		netMu.Unlock()
		return fmt.Errorf("o prazo acabou: a rede anterior já foi restaurada")
	}
	p.Confirmed = true // marca antes de chamar o helper: uma segunda confirmação simultânea é recusada
	netMu.Unlock()
	if _, err := s.runHelper(ctx, "net-confirm"); err != nil {
		netMu.Lock()
		p.Confirmed = false
		netMu.Unlock()
		return err
	}
	return nil
}
