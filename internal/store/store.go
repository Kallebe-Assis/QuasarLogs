// Package store concentra as consultas ao banco usadas pela API.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrNotFound  = errors.New("não encontrado")
	ErrDuplicate = errors.New("já existe")
)

type Store struct{ Pool *pgxpool.Pool }

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// ---------------- usuários e sessões ----------------

type User struct {
	ID          int        `json:"id"`
	Username    string     `json:"username"`
	Name        string     `json:"name"`
	Role        string     `json:"role"`
	Active      bool       `json:"active"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
	hash        string
}

const userCols = `id, username, name, role, active, created_at, last_login_at, password_hash`

func scanUser(row pgx.Row) (*User, error) {
	u := &User{}
	err := row.Scan(&u.ID, &u.Username, &u.Name, &u.Role, &u.Active, &u.CreatedAt, &u.LastLoginAt, &u.hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (u *User) CheckPassword(pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(u.hash), []byte(pw)) == nil
}

var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("quasar-logs-dummy"), 11)

// DummyPasswordCheck gasta o mesmo tempo de uma conferência de senha de verdade.
func DummyPasswordCheck(pw string) { bcrypt.CompareHashAndPassword(dummyHash, []byte(pw)) }

func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), 11)
	return string(b), err
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) UserByUsername(ctx context.Context, username string) (*User, error) {
	return scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE lower(username)=lower($1)`, username))
}

func (s *Store) UserByID(ctx context.Context, id int) (*User, error) {
	return scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id=$1`, id))
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) CreateUser(ctx context.Context, username, name, password, role string) (*User, error) {
	h, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	var exists bool // o login ignora maiúsculas: «Admin» e «admin» seriam o mesmo usuário
	s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE lower(username)=lower($1))`, strings.TrimSpace(username)).Scan(&exists)
	if exists {
		return nil, ErrDuplicate
	}
	u, err := scanUser(s.Pool.QueryRow(ctx, `INSERT INTO users(username, name, password_hash, role) VALUES($1,$2,$3,$4) RETURNING `+userCols,
		strings.TrimSpace(username), strings.TrimSpace(name), h, role))
	if isUnique(err) {
		return nil, ErrDuplicate
	}
	return u, err
}

func (s *Store) UpdateUser(ctx context.Context, id int, name, role string, active bool) error {
	t, err := s.Pool.Exec(ctx, `UPDATE users SET name=$2, role=$3, active=$4 WHERE id=$1`, id, strings.TrimSpace(name), role, active)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err == nil && !active {
		s.Pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, id)
	}
	return err
}

func (s *Store) SetPassword(ctx context.Context, id int, password string) error {
	h, err := HashPassword(password)
	if err != nil {
		return err
	}
	t, err := s.Pool.Exec(ctx, `UPDATE users SET password_hash=$2 WHERE id=$1`, id, h)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Store) DeleteUser(ctx context.Context, id int) error {
	t, err := s.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, id)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Store) CountActiveAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE role='admin' AND active`).Scan(&n)
	return n, err
}

func tokenHash(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}

// CreateSession devolve o token em claro (só o hash fica no banco).
func (s *Store) CreateSession(ctx context.Context, userID int, ttl time.Duration, ip, ua string) (string, error) {
	b := make([]byte, 32)
	rand.Read(b)
	tok := hex.EncodeToString(b)
	if len(ua) > 300 {
		ua = ua[:300]
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO sessions(token_hash, user_id, expires_at, ip, user_agent) VALUES($1,$2,$3,$4,$5)`,
		tokenHash(tok), userID, time.Now().Add(ttl), ip, ua)
	if err == nil {
		s.Pool.Exec(ctx, `UPDATE users SET last_login_at=now() WHERE id=$1`, userID)
	}
	return tok, err
}

// UserBySession devolve o usuário dono do token, se a sessão for válida e ele estiver ativo.
func (s *Store) UserBySession(ctx context.Context, tok string) (*User, error) {
	return scanUser(s.Pool.QueryRow(ctx, `SELECT u.id, u.username, u.name, u.role, u.active, u.created_at, u.last_login_at, u.password_hash
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash=$1 AND s.expires_at > now() AND u.active`, tokenHash(tok)))
}

func (s *Store) DeleteSession(ctx context.Context, tok string) {
	s.Pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash=$1`, tokenHash(tok))
}

// ---------------- auditoria ----------------

type AuditEvent struct {
	ID       int64           `json:"id"`
	At       time.Time       `json:"at"`
	Username string          `json:"username"`
	Action   string          `json:"action"`
	Detail   json.RawMessage `json:"detail"`
	IP       string          `json:"ip"`
}

func (s *Store) Audit(ctx context.Context, userID *int, username, action string, detail map[string]any, ip string) {
	if detail == nil {
		detail = map[string]any{}
	}
	raw, _ := json.Marshal(detail)
	s.Pool.Exec(ctx, `INSERT INTO audit_events(user_id, username, action, detail, ip) VALUES($1,$2,$3,$4,$5)`, userID, username, action, raw, ip)
}

// ListAudit lista os eventos mais recentes; q procura em usuário, ação, detalhe e IP (todas as palavras),
// group filtra pelo começo da ação (ex.: "login", "equipamento").
func (s *Store) ListAudit(ctx context.Context, limit int, q, group string) ([]AuditEvent, error) {
	conds := []string{"true"}
	args := []any{limit}
	inc, exc := SearchTerms(q)
	hay := `(username || ' ' || action || ' ' || detail::text || ' ' || ip)`
	for _, t := range inc {
		args = append(args, likeEscape(t))
		conds = append(conds, fmt.Sprintf("%s ILIKE $%d", hay, len(args)))
	}
	for _, t := range exc {
		args = append(args, likeEscape(t))
		conds = append(conds, fmt.Sprintf("%s NOT ILIKE $%d", hay, len(args)))
	}
	if g := strings.TrimSpace(group); g != "" {
		args = append(args, g+"%")
		conds = append(conds, fmt.Sprintf("action LIKE $%d", len(args)))
	}
	rows, err := s.Pool.Query(ctx, `SELECT id, at, username, action, detail, ip FROM audit_events WHERE `+strings.Join(conds, " AND ")+` ORDER BY at DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEvent{}
	for rows.Next() {
		var e AuditEvent
		if err := rows.Scan(&e.ID, &e.At, &e.Username, &e.Action, &e.Detail, &e.IP); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---------------- equipamentos ----------------

type Device struct {
	ID           int        `json:"id"`
	IP           string     `json:"ip"`
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	Kind         string     `json:"kind"`
	Vendor       string     `json:"vendor"`
	Enabled      bool       `json:"enabled"`
	Source       string     `json:"source"`
	ExternalID   *string    `json:"external_id"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	LastLogAt    *time.Time `json:"last_log_at"`
	LastHostname string     `json:"last_hostname"`
	Logs24h      int64      `json:"logs_24h"`
	ExtraIPs     []string   `json:"extra_ips"` // IPs extras (vindos do NetQuasar) que também mandam logs por ele
}

type DeviceInput struct {
	IP          string `json:"ip"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Kind        string `json:"kind"`
	Vendor      string `json:"vendor"`
	Enabled     bool   `json:"enabled"`
}

var DeviceKinds = map[string]bool{"olt": true, "mikrotik": true, "roteador": true, "switch": true, "servidor": true, "appliance": true, "outro": true}

func NormalizeIP(s string) (netip.Prefix, error) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return netip.Prefix{}, errors.New("IP inválido")
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

func (in *DeviceInput) Validate() (netip.Prefix, error) {
	p, err := NormalizeIP(in.IP)
	if err != nil {
		return p, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		in.Name = p.Addr().String()
	}
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	if !DeviceKinds[in.Kind] {
		in.Kind = "outro"
	}
	in.Vendor = strings.TrimSpace(in.Vendor)
	in.Description = strings.TrimSpace(in.Description)
	return p, nil
}

const deviceCols = `d.id, host(d.ip), d.name, d.description, d.kind, d.vendor, d.enabled, d.source, d.external_id,
	d.created_at, d.updated_at, d.last_log_at, d.last_hostname,
	COALESCE((SELECT array_agg(host(x.ip) ORDER BY x.ip) FROM device_ips x WHERE x.device_id = d.id), '{}')`

func scanDevice(row pgx.Row, extra ...any) (*Device, error) {
	d := &Device{}
	dst := []any{&d.ID, &d.IP, &d.Name, &d.Description, &d.Kind, &d.Vendor, &d.Enabled, &d.Source, &d.ExternalID,
		&d.CreatedAt, &d.UpdatedAt, &d.LastLogAt, &d.LastHostname, &d.ExtraIPs}
	if len(extra) > 0 {
		dst = append(dst, &d.Logs24h)
	}
	err := row.Scan(dst...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+deviceCols+`, COALESCE(st.n, 0)
		FROM devices d
		LEFT JOIN (SELECT device_id, sum(count)::bigint n FROM log_stats_hourly WHERE hour >= now() - interval '24 hours' GROUP BY device_id) st
		  ON st.device_id = d.id
		ORDER BY d.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *Store) DeviceByID(ctx context.Context, id int) (*Device, error) {
	return scanDevice(s.Pool.QueryRow(ctx, `SELECT `+deviceCols+` FROM devices d WHERE d.id=$1`, id))
}

func (s *Store) CreateDevice(ctx context.Context, in DeviceInput) (*Device, error) {
	ip, err := in.Validate()
	if err != nil {
		return nil, err
	}
	d, err := scanDevice(s.Pool.QueryRow(ctx, `INSERT INTO devices(ip, name, description, kind, vendor, enabled)
		VALUES($1,$2,$3,$4,$5,$6) RETURNING `+strings.ReplaceAll(deviceCols, "d.", ""),
		ip, in.Name, in.Description, in.Kind, in.Vendor, in.Enabled))
	if isUnique(err) {
		return nil, ErrDuplicate
	}
	if err == nil {
		s.Pool.Exec(ctx, `DELETE FROM unknown_sources WHERE ip=$1`, ip)
	}
	return d, err
}

func (s *Store) UpdateDevice(ctx context.Context, id int, in DeviceInput) (*Device, error) {
	ip, err := in.Validate()
	if err != nil {
		return nil, err
	}
	d, err := scanDevice(s.Pool.QueryRow(ctx, `UPDATE devices SET ip=$2, name=$3, description=$4, kind=$5, vendor=$6, enabled=$7, updated_at=now()
		WHERE id=$1 RETURNING `+strings.ReplaceAll(deviceCols, "d.", ""),
		id, ip, in.Name, in.Description, in.Kind, in.Vendor, in.Enabled))
	if isUnique(err) {
		return nil, ErrDuplicate
	}
	return d, err
}

func (s *Store) DeleteDevice(ctx context.Context, id int) error {
	t, err := s.Pool.Exec(ctx, `DELETE FROM devices WHERE id=$1`, id)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

type UnknownSource struct {
	IP           string    `json:"ip"`
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `json:"last_seen"`
	Hits         int64     `json:"hits"`
	LastHostname string    `json:"last_hostname"`
	LastMessage  string    `json:"last_message"`
}

func (s *Store) ListUnknown(ctx context.Context) ([]UnknownSource, error) {
	rows, err := s.Pool.Query(ctx, `SELECT host(ip), first_seen, last_seen, hits, last_hostname, last_message
		FROM unknown_sources u WHERE NOT EXISTS (SELECT 1 FROM devices d WHERE d.ip = u.ip) AND NOT EXISTS (SELECT 1 FROM device_ips x WHERE x.ip = u.ip) ORDER BY last_seen DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UnknownSource{}
	for rows.Next() {
		var u UnknownSource
		if err := rows.Scan(&u.IP, &u.FirstSeen, &u.LastSeen, &u.Hits, &u.LastHostname, &u.LastMessage); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) DeleteUnknown(ctx context.Context, ip string) error {
	p, err := NormalizeIP(ip)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM unknown_sources WHERE ip=$1`, p)
	return err
}

// ---------------- sincronização com o NetQuasar ----------------

type SyncDevice struct {
	ExternalID  string `json:"external_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	IPv4        string `json:"ipv4"`
	Kind        string `json:"type"`
	Vendor      string `json:"vendor"`
	Status      string `json:"status"` // active | inactive (qualquer coisa diferente de active desativa)
	// IPs extras (também autorizados a mandar logs em nome deste equipamento).
	ExtraIPs []string `json:"extra_ips"`
}

// errNoIP: equipamento do NetQuasar sem nenhum IP (não há o que autorizar).
var errNoIP = errors.New("sem IP")

type SyncResult struct {
	Created  int      `json:"created"`
	Updated  int      `json:"updated"`
	Disabled int      `json:"disabled"`
	Deleted  int      `json:"deleted"`
	Skipped  int      `json:"skipped"` // sem IP no NetQuasar (ex.: gerador): não entram na whitelist
	Errors   []string `json:"errors"`
}

// UpsertFromNetQuasar cria/atualiza pelo external_id (ou, se não houver, pelo IP).
// Equipamento não ativo fica desativado (sai da whitelist), mas o histórico de logs continua.
// fullSync+disableMissing: a lista é completa e quem não veio é desativado.
func (s *Store) UpsertFromNetQuasar(ctx context.Context, list []SyncDevice, fullSync, disableMissing bool) (SyncResult, error) {
	return s.syncNetQuasar(ctx, list, "", fullSync && disableMissing)
}

// SyncPageFromNetQuasar grava um lote da sincronização completa do NetQuasar (devices.sync, em lotes de 200 com
// o mesmo sync_id). No último lote, com disableMissing, desativa os equipamentos do NetQuasar que não vieram em
// nenhum lote desse sync_id. complete = chegou o último lote E todos os lotes desse sync_id chegaram (um lote perdido
// não pode desativar equipamentos de verdade).
func (s *Store) SyncPageFromNetQuasar(ctx context.Context, list []SyncDevice, syncID string, complete, disableMissing bool) (SyncResult, error) {
	res, err := s.syncNetQuasar(ctx, list, syncID, false)
	if err != nil || !complete || !disableMissing || syncID == "" {
		return res, err
	}
	t, err := s.Pool.Exec(ctx, `UPDATE devices SET enabled=false, updated_at=now()
		WHERE source='netquasar' AND enabled AND nq_sync_id IS DISTINCT FROM $1`, syncID)
	if err != nil {
		return res, err
	}
	res.Disabled += int(t.RowsAffected())
	return res, nil
}

func (s *Store) syncNetQuasar(ctx context.Context, list []SyncDevice, syncID string, disableMissing bool) (SyncResult, error) {
	res := SyncResult{Errors: []string{}}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)
	seen := []string{}
	for _, d := range list {
		d.ExternalID = strings.TrimSpace(d.ExternalID)
		if d.ExternalID == "" {
			res.Errors = append(res.Errors, "equipamento sem external_id ignorado")
			continue
		}
		seen = append(seen, d.ExternalID)
		// cada equipamento num savepoint: um erro (ex.: IP repetido) não derruba os outros
		sp, err := tx.Begin(ctx)
		if err != nil {
			return res, err
		}
		kind, err := upsertOne(ctx, sp, d)
		if err != nil {
			sp.Rollback(ctx)
			if errors.Is(err, errNoIP) {
				res.Skipped++
				// sem IP: se já existia (tinha IP antes), sai da whitelist
				if t, e := tx.Exec(ctx, `UPDATE devices SET enabled=false, updated_at=now()
					WHERE source='netquasar' AND external_id=$1 AND enabled`, d.ExternalID); e == nil {
					res.Disabled += int(t.RowsAffected())
				}
				continue
			}
			res.Errors = append(res.Errors, label(d)+": "+err.Error())
			continue
		}
		if err := sp.Commit(ctx); err != nil {
			return res, err
		}
		switch kind {
		case "created":
			res.Created++
		case "disabled":
			res.Disabled++
		default:
			res.Updated++
		}
	}
	if syncID != "" && len(seen) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE devices SET nq_sync_id=$1 WHERE source='netquasar' AND external_id = ANY($2)`, syncID, seen); err != nil {
			return res, err
		}
	}
	// lista vazia (NetQuasar novo ou mal configurado) nunca desativa todo mundo
	if disableMissing && len(seen) > 0 {
		t, err := tx.Exec(ctx, `UPDATE devices SET enabled=false, updated_at=now()
			WHERE source='netquasar' AND enabled AND NOT (external_id = ANY($1))`, seen)
		if err != nil {
			return res, err
		}
		res.Disabled += int(t.RowsAffected())
	}
	return res, tx.Commit(ctx)
}

func label(d SyncDevice) string {
	if d.Name != "" {
		return d.Name + " (" + d.ExternalID + ")"
	}
	return d.ExternalID
}

func upsertOne(ctx context.Context, tx pgx.Tx, d SyncDevice) (string, error) {
	extras := []netip.Prefix{}
	for _, e := range d.ExtraIPs {
		if p, err := NormalizeIP(e); err == nil {
			extras = append(extras, p)
		}
	}
	if strings.TrimSpace(d.IPv4) == "" {
		if len(extras) == 0 {
			return "", errNoIP
		}
		// sem IP principal: o primeiro IP extra vira o principal
		d.IPv4, extras = extras[0].Addr().String(), extras[1:]
	}
	kind, err := upsertMain(ctx, tx, d)
	if err != nil {
		return "", err
	}
	return kind, setExtraIPs(ctx, tx, d.ExternalID, extras)
}

// setExtraIPs troca os IPs extras do equipamento. IP que já é o principal de outro equipamento, ou extra de
// outro, é ignorado (o cadastro do outro vale).
func setExtraIPs(ctx context.Context, tx pgx.Tx, externalID string, extras []netip.Prefix) error {
	var id int
	var main netip.Prefix
	if err := tx.QueryRow(ctx, `SELECT id, ip FROM devices WHERE source='netquasar' AND external_id=$1`, externalID).Scan(&id, &main); err != nil {
		return err
	}
	keep := []netip.Prefix{}
	for _, p := range extras {
		if p != main {
			keep = append(keep, p)
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM device_ips WHERE device_id=$1 AND NOT (ip = ANY($2))`, id, keep); err != nil {
		return err
	}
	for _, p := range keep {
		if _, err := tx.Exec(ctx, `INSERT INTO device_ips(ip, device_id, note) SELECT $1, $2, 'NetQuasar'
			WHERE NOT EXISTS (SELECT 1 FROM devices WHERE ip=$1)
			ON CONFLICT (ip) DO NOTHING`, p, id); err != nil {
			return err
		}
		tx.Exec(ctx, `DELETE FROM unknown_sources WHERE ip=$1`, p)
	}
	return nil
}

func upsertMain(ctx context.Context, tx pgx.Tx, d SyncDevice) (string, error) {
	st := strings.ToLower(strings.TrimSpace(d.Status))
	in := DeviceInput{IP: d.IPv4, Name: d.Name, Description: d.Description, Kind: d.Kind, Vendor: d.Vendor,
		Enabled: st == "active" || st == "ativo"}
	ip, err := in.Validate()
	if err != nil {
		return "", err
	}
	var id int
	err = tx.QueryRow(ctx, `SELECT id FROM devices WHERE source='netquasar' AND external_id=$1`, d.ExternalID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// mesmo IP cadastrado à mão: passa a ser gerenciado pelo NetQuasar
		err = tx.QueryRow(ctx, `SELECT id FROM devices WHERE ip=$1 AND source='manual'`, ip).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			if _, err := tx.Exec(ctx, `INSERT INTO devices(ip, name, description, kind, vendor, enabled, source, external_id)
				VALUES($1,$2,$3,$4,$5,$6,'netquasar',$7)`, ip, in.Name, in.Description, in.Kind, in.Vendor, in.Enabled, d.ExternalID); err != nil {
				if isUnique(err) {
					return "", errors.New("IP já pertence a outro equipamento")
				}
				return "", err
			}
			tx.Exec(ctx, `DELETE FROM unknown_sources WHERE ip=$1`, ip)
			return "created", nil
		}
	}
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `UPDATE devices SET ip=$2, name=$3, description=$4, kind=$5, vendor=$6, enabled=$7,
		source='netquasar', external_id=$8, updated_at=now() WHERE id=$1`,
		id, ip, in.Name, in.Description, in.Kind, in.Vendor, in.Enabled, d.ExternalID)
	if isUnique(err) {
		return "", errors.New("o IP " + ip.Addr().String() + " já pertence a outro equipamento")
	}
	if err != nil {
		return "", err
	}
	if !in.Enabled {
		return "disabled", nil
	}
	return "updated", nil
}

// DisableFromNetQuasar desativa equipamentos apagados no NetQuasar.
func (s *Store) DisableFromNetQuasar(ctx context.Context, ids []string) (int, error) {
	t, err := s.Pool.Exec(ctx, `UPDATE devices SET enabled=false, updated_at=now() WHERE source='netquasar' AND external_id = ANY($1)`, ids)
	if err != nil {
		return 0, err
	}
	return int(t.RowsAffected()), nil
}

func (s *Store) LogWebhook(ctx context.Context, event string, ok bool, devices int, errText, ip string) {
	s.Pool.Exec(ctx, `INSERT INTO webhook_deliveries(event, ok, devices, error, remote_ip) VALUES($1,$2,$3,$4,$5)`, event, ok, devices, errText, ip)
}

type WebhookDelivery struct {
	At       time.Time `json:"at"`
	Event    string    `json:"event"`
	OK       bool      `json:"ok"`
	Devices  int       `json:"devices"`
	Error    string    `json:"error"`
	RemoteIP string    `json:"remote_ip"`
}

func (s *Store) ListWebhooks(ctx context.Context, limit int) ([]WebhookDelivery, error) {
	rows, err := s.Pool.Query(ctx, `SELECT at, event, ok, devices, error, remote_ip FROM webhook_deliveries ORDER BY at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebhookDelivery{}
	for rows.Next() {
		var w WebhookDelivery
		if err := rows.Scan(&w.At, &w.Event, &w.OK, &w.Devices, &w.Error, &w.RemoteIP); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// DeleteUserSessions encerra as sessões do usuário (troca de senha), exceto a do token informado.
func (s *Store) DeleteUserSessions(ctx context.Context, userID int, exceptToken string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1 AND token_hash <> $2`, userID, tokenHash(exceptToken))
	return err
}
