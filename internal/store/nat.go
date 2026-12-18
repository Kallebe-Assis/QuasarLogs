package store

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// NatRow é uma linha agrupada do NAT: o IP privado saiu pelo IP público nessas portas entre First e Last.
type NatRow struct {
	ID         int64     `json:"id"`
	First      time.Time `json:"first"`
	Last       time.Time `json:"last"`
	DeviceID   *int32    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	SourceIP   string    `json:"source_ip"`
	PrivateIP  string    `json:"private_ip"`
	PublicIP   string    `json:"public_ip"`
	Ports      []int32   `json:"ports"`
	PortCount  int       `json:"port_count"`
	Hits       int       `json:"hits"`
	Protocols  string    `json:"protocols"`
}

type NatFilter struct {
	From, To  time.Time
	PublicIP  string
	Port      int // 0 = qualquer
	PrivateIP string
	DeviceIDs []int
	// Slack: quanto antes de From um grupo pode ter começado e ainda cobrir From (janela + folga).
	Slack time.Duration
	Limit int
}

const natMaxPortsShown = 300

func natAddr(s, what string) (*netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if p, err := netip.ParsePrefix(s); err == nil {
		p = p.Masked()
		return &p, nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return nil, fmt.Errorf("%s inválido", what)
	}
	a = a.Unmap()
	p := netip.PrefixFrom(a, a.BitLen())
	return &p, nil
}

// SearchNat encontra quem usou um IP público (e porta) num intervalo de tempo, ou por onde um IP privado saiu.
// A busca é exata: uma linha só aparece se o intervalo [primeira, última] dela encosta no período pedido e,
// quando a porta é informada, se a porta está na lista de portas da linha.
func (s *Store) SearchNat(ctx context.Context, f NatFilter) ([]NatRow, error) {
	// received_at = primeira conexão do grupo; o grupo dura no máximo a janela, então o filtro em received_at
	// com a folga aproveita as partições e o índice, e last_at >= From completa a sobreposição.
	where, args, err := f.natWhere()
	if err != nil {
		return nil, err
	}
	if f.Limit <= 0 || f.Limit > 2000 {
		f.Limit = 500
	}
	q := fmt.Sprintf(`SELECT n.id, n.received_at, n.last_at, n.device_id, COALESCE(d.name, ''), host(n.source_ip),
		host(n.private_ip), host(n.public_ip), n.ports[1:%d], cardinality(n.ports), n.hits, n.protocols
		FROM nat_sessions n LEFT JOIN devices d ON d.id = n.device_id
		WHERE %s ORDER BY n.received_at DESC, n.id DESC LIMIT %d`, natMaxPortsShown, where, f.Limit)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NatRow{}
	for rows.Next() {
		var r NatRow
		if err := rows.Scan(&r.ID, &r.First, &r.Last, &r.DeviceID, &r.DeviceName, &r.SourceIP, &r.PrivateIP, &r.PublicIP,
			&r.Ports, &r.PortCount, &r.Hits, &r.Protocols); err != nil {
			return nil, err
		}
		if r.Ports == nil {
			r.Ports = []int32{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// NatPair é o resumo de um IP privado saindo por um IP público num equipamento, no período pedido.
type NatPair struct {
	DeviceID   *int32    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	SourceIP   string    `json:"source_ip"`
	PrivateIP  string    `json:"private_ip"`
	PublicIP   string    `json:"public_ip"`
	First      time.Time `json:"first"`
	Last       time.Time `json:"last"`
	Hits       int64     `json:"hits"`
	Groups     int64     `json:"groups"` // linhas agrupadas (detalhe ao expandir)
}

// natWhere monta o WHERE comum da busca de NAT. Sem IP nenhum, lista o que passou no período.
func (f *NatFilter) natWhere() (string, []any, error) {
	pub, err := natAddr(f.PublicIP, "IP público")
	if err != nil {
		return "", nil, err
	}
	priv, err := natAddr(f.PrivateIP, "IP privado")
	if err != nil {
		return "", nil, err
	}
	if !f.From.Before(f.To) {
		return "", nil, errors.New("a data inicial precisa ser antes da final")
	}
	if f.Slack <= 0 {
		f.Slack = 10 * time.Minute
	}
	conds := []string{"n.received_at >= $1", "n.received_at <= $2", "n.last_at >= $3"}
	args := []any{f.From.Add(-f.Slack), f.To, f.From}
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if pub != nil {
		if pub.IsSingleIP() {
			add("n.public_ip = ?", *pub)
		} else {
			add("n.public_ip <<= ?", *pub)
		}
	}
	if priv != nil {
		if priv.IsSingleIP() {
			add("n.private_ip = ?", *priv)
		} else {
			add("n.private_ip <<= ?", *priv)
		}
	}
	if f.Port > 0 {
		add("n.ports @> ARRAY[?::int]", f.Port)
	}
	if len(f.DeviceIDs) > 0 {
		add("n.device_id = ANY(?)", f.DeviceIDs)
	}
	return strings.Join(conds, " AND "), args, nil
}

// SearchNatPairs agrupa por equipamento + IP privado + IP público: "por onde cada cliente saiu".
func (s *Store) SearchNatPairs(ctx context.Context, f NatFilter) ([]NatPair, error) {
	where, args, err := f.natWhere()
	if err != nil {
		return nil, err
	}
	if f.Limit <= 0 || f.Limit > 2000 {
		f.Limit = 500
	}
	q := fmt.Sprintf(`SELECT n.device_id, COALESCE(max(d.name), ''), host(n.source_ip), host(n.private_ip), host(n.public_ip),
		min(n.received_at), max(n.last_at), sum(n.hits), count(*)
		FROM nat_sessions n LEFT JOIN devices d ON d.id = n.device_id
		WHERE %s GROUP BY n.device_id, n.source_ip, n.private_ip, n.public_ip
		ORDER BY max(n.last_at) DESC LIMIT %d`, where, f.Limit)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NatPair{}
	for rows.Next() {
		var p NatPair
		if err := rows.Scan(&p.DeviceID, &p.DeviceName, &p.SourceIP, &p.PrivateIP, &p.PublicIP, &p.First, &p.Last, &p.Hits, &p.Groups); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
