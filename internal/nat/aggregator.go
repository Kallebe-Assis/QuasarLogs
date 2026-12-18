package nat

import (
	"bufio"
	"context"
	"encoding/json"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Modos de tratamento das linhas de NAT por conexão.
const (
	ModeAggregate = "aggregate" // agrupa (padrão)
	ModeRaw       = "raw"       // grava cada linha na tabela de logs, como antes
	ModeIgnore    = "ignore"    // descarta
)

const (
	maxPortsPerGroup = 4096    // grupo com mais portas que isso é gravado antes do fim da janela
	maxOpenGroups    = 400_000 // limite de memória: grupos abertos ao mesmo tempo
	maxPendingRows   = 300_000 // ~75 MB: com o banco fora, mais que isso ameaça a memória do contêiner (2 GB com o PostgreSQL)
	tick             = 5 * time.Second
	copyChunk        = 5000
)

type key struct {
	dev            int32
	src, priv, pub netip.Addr
}

type group struct {
	first, last time.Time
	ports       map[uint16]struct{}
	hits        int
	protos      []string
}

// Row é uma linha agrupada, pronta para gravar.
type Row struct {
	First     time.Time  `json:"f"`
	Last      time.Time  `json:"l"`
	DeviceID  *int32     `json:"d,omitempty"`
	Source    netip.Addr `json:"s"`
	Private   netip.Addr `json:"p"`
	Public    netip.Addr `json:"q"`
	Ports     []int32    `json:"o"`
	Hits      int        `json:"h"`
	Protocols string     `json:"t"`
}

// Stats contadores desde o início do processo.
type Stats struct {
	Mode          string  `json:"mode"`
	WindowMinutes int     `json:"window_minutes"`
	Received      int64   `json:"received"`      // linhas de NAT por conexão recebidas
	RowsStored    int64   `json:"rows_stored"`   // linhas agrupadas gravadas
	EventsStored  int64   `json:"events_stored"` // linhas de log que essas linhas agrupadas representam
	Ignored       int64   `json:"ignored"`       // descartadas porque o modo é «ignorar»
	Discarded     int64   `json:"discarded"`     // descartadas porque a gravação estava pausada
	Lost          int64   `json:"lost"`          // descartadas por acúmulo (banco fora por muito tempo)
	OpenGroups    int     `json:"open_groups"`   // grupos ainda na janela (em memória)
	Pending       int     `json:"pending"`       // grupos prontos esperando o banco
	RecvPerSec    float64 `json:"recv_per_sec"`  // linhas de NAT recebidas por segundo (último minuto)
	RowsPerMin    float64 `json:"rows_per_min"`  // linhas gravadas por minuto (último minuto)
	Paused        bool    `json:"paused"`
	PauseReason   string  `json:"pause_reason,omitempty"`
	PausedSince   string  `json:"paused_since,omitempty"`
	LastError     string  `json:"last_error,omitempty"`
}

type Aggregator struct {
	pool      *pgxpool.Pool
	spoolPath string
	audit     func(ctx context.Context, action string, detail map[string]any)

	mode   atomic.Pointer[string]
	window atomic.Int64 // nanossegundos

	paused      atomic.Bool
	pauseMu     sync.Mutex
	pauseReason string
	pausedSince time.Time

	mu     sync.Mutex
	groups map[key]*group

	pmu     sync.Mutex
	pending []Row
	trimmed uint64 // linhas já tiradas do começo de pending pelo limite (o write usa para não errar a conta)

	received, rowsStored, eventsStored, ignored, discarded, lost atomic.Int64

	smu     sync.Mutex
	lastErr string
	ring    [13][2]int64 // amostras (recebidas, gravadas) a cada 5 s
	ringPos int
}

func New(pool *pgxpool.Pool, dataDir string, audit func(context.Context, string, map[string]any)) *Aggregator {
	a := &Aggregator{pool: pool, spoolPath: filepath.Join(dataDir, "nat-pendentes.jsonl"), audit: audit, groups: map[key]*group{}}
	a.Configure(ModeAggregate, 5)
	return a
}

// Configure aplica o modo e a janela (minutos). Vale para os próximos eventos.
func (a *Aggregator) Configure(mode string, windowMinutes int) {
	switch mode {
	case ModeAggregate, ModeRaw, ModeIgnore:
	default:
		mode = ModeAggregate
	}
	if windowMinutes < 1 || windowMinutes > 60 {
		windowMinutes = 5
	}
	a.mode.Store(&mode)
	a.window.Store(int64(time.Duration(windowMinutes) * time.Minute))
}

func (a *Aggregator) Mode() string { return *a.mode.Load() }

// SetPaused liga/desliga a pausa da gravação de NAT (guarda de espaço).
func (a *Aggregator) SetPaused(p bool, reason string) {
	a.pauseMu.Lock()
	defer a.pauseMu.Unlock()
	was := a.paused.Load()
	if p {
		a.pauseReason = reason
		if !was {
			a.pausedSince = time.Now()
		}
	} else {
		a.pauseReason = ""
		a.pausedSince = time.Time{}
	}
	a.paused.Store(p)
	if was != p {
		if p {
			log.Printf("nat: gravação PAUSADA: %s", reason)
			if a.audit != nil {
				a.audit(context.Background(), "nat.pausou", map[string]any{"motivo": reason})
			}
		} else {
			log.Printf("nat: gravação retomada")
			if a.audit != nil {
				a.audit(context.Background(), "nat.retomou", nil)
			}
		}
	}
}

// Handle trata a mensagem se for uma tradução NAT por conexão. Devolve true quando a mensagem foi consumida
// aqui (agrupada ou descartada) e não deve ir para a tabela de logs.
func (a *Aggregator) Handle(dev int32, src netip.Addr, at time.Time, msg string) bool {
	mode := a.Mode()
	if mode == ModeRaw {
		return false
	}
	ev, ok := Parse(msg)
	if !ok {
		return false
	}
	a.received.Add(1)
	if mode == ModeIgnore {
		a.ignored.Add(1)
		return true
	}
	if a.paused.Load() {
		a.discarded.Add(1)
		return true
	}
	k := key{dev: dev, src: src, priv: ev.Private, pub: ev.Public}
	a.mu.Lock()
	g := a.groups[k]
	if g == nil {
		g = &group{first: at, last: at, ports: make(map[uint16]struct{}, 8)}
		a.groups[k] = g
	}
	if at.Before(g.first) {
		g.first = at
	}
	if at.After(g.last) {
		g.last = at
	}
	g.hits++
	g.ports[uint16(ev.PubPort)] = struct{}{}
	if ev.Proto != "" && !contains(g.protos, ev.Proto) && len(g.protos) < 8 {
		g.protos = append(g.protos, ev.Proto)
	}
	var full *Row
	if len(g.ports) >= maxPortsPerGroup {
		r := g.row(k)
		full = &r
		delete(a.groups, k)
	}
	a.mu.Unlock()
	if full != nil {
		a.enqueue([]Row{*full})
	}
	return true
}

func contains(l []string, s string) bool {
	for _, v := range l {
		if v == s {
			return true
		}
	}
	return false
}

func (g *group) row(k key) Row {
	ps := make([]int32, 0, len(g.ports))
	for p := range g.ports {
		ps = append(ps, int32(p))
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i] < ps[j] })
	r := Row{First: g.first, Last: g.last, Source: k.src, Private: k.priv, Public: k.pub, Ports: ps, Hits: g.hits, Protocols: strings.Join(g.protos, ",")}
	if k.dev != 0 {
		d := k.dev
		r.DeviceID = &d
	}
	return r
}

// collect tira os grupos que já completaram a janela (ou todos, com all=true).
func (a *Aggregator) collect(now time.Time, all bool) []Row {
	window := time.Duration(a.window.Load())
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []Row
	for k, g := range a.groups {
		if all || now.Sub(g.first) >= window {
			out = append(out, g.row(k))
			delete(a.groups, k)
		}
	}
	if len(a.groups) > maxOpenGroups { // rede grande demais para a janela: grava os mais velhos antes
		type kv struct {
			k key
			g *group
		}
		rest := make([]kv, 0, len(a.groups))
		for k, g := range a.groups {
			rest = append(rest, kv{k, g})
		}
		sort.Slice(rest, func(i, j int) bool { return rest[i].g.first.Before(rest[j].g.first) })
		for _, e := range rest[:len(rest)-maxOpenGroups/2] {
			out = append(out, e.g.row(e.k))
			delete(a.groups, e.k)
		}
	}
	return out
}

func (a *Aggregator) enqueue(rows []Row) {
	if len(rows) == 0 {
		return
	}
	a.pmu.Lock()
	a.pending = append(a.pending, rows...)
	if over := len(a.pending) - maxPendingRows; over > 0 {
		lost := 0
		for _, r := range a.pending[:over] {
			lost += r.Hits
		}
		a.pending = a.pending[over:] // sem copiar tudo: o próximo append que crescer o vetor solta o começo
		a.trimmed += uint64(over)
		a.lost.Add(int64(lost))
		log.Printf("nat: banco sem gravar há muito tempo; descartei %d grupos antigos (%d logs)", over, lost)
	}
	a.pmu.Unlock()
}

// Run grava os grupos prontos a cada 5 s até o contexto acabar; na saída grava tudo o que estiver aberto.
func (a *Aggregator) Run(ctx context.Context) {
	a.replaySpool()
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			a.enqueue(a.collect(time.Now(), true))
			fctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			a.write(fctx)
			cancel()
			a.spillPending()
			return
		case now := <-t.C:
			a.enqueue(a.collect(now, false))
			wctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			a.write(wctx)
			cancel()
			a.sample()
		}
	}
}

// Flush grava já tudo o que está em memória (usado nos testes).
func (a *Aggregator) Flush(ctx context.Context) error {
	a.enqueue(a.collect(time.Now(), true))
	return a.write(ctx)
}

var copyCols = []string{"received_at", "last_at", "device_id", "source_ip", "private_ip", "public_ip", "ports", "hits", "protocols"}

func pfx(ip netip.Addr) netip.Prefix { return netip.PrefixFrom(ip, ip.BitLen()) }

func (a *Aggregator) write(ctx context.Context) error {
	for {
		a.pmu.Lock()
		n := len(a.pending)
		if n > copyChunk {
			n = copyChunk
		}
		chunk := append([]Row(nil), a.pending[:n]...)
		t0 := a.trimmed
		a.pmu.Unlock()
		if n == 0 {
			return nil
		}
		_, err := a.pool.CopyFrom(ctx, pgx.Identifier{"nat_sessions"}, copyCols, pgx.CopyFromSlice(len(chunk), func(i int) ([]any, error) {
			r := chunk[i]
			return []any{r.First, r.Last, r.DeviceID, pfx(r.Source), pfx(r.Private), pfx(r.Public), r.Ports, r.Hits, r.Protocols}, nil
		}))
		a.smu.Lock()
		if err != nil {
			a.lastErr = time.Now().Format("02/01 15:04:05") + " " + err.Error()
		} else {
			a.lastErr = ""
		}
		a.smu.Unlock()
		if err != nil {
			log.Printf("nat: falha ao gravar %d grupos: %v (tento de novo)", len(chunk), err)
			return err
		}
		ev := 0
		for _, r := range chunk {
			ev += r.Hits
		}
		a.rowsStored.Add(int64(len(chunk)))
		a.eventsStored.Add(int64(ev))
		a.pmu.Lock()
		// se o limite cortou o começo enquanto gravávamos, parte do lote já saiu de pending: só tira o resto
		gone := int(a.trimmed - t0)
		if gone > n {
			gone = n
		}
		a.pending = a.pending[n-gone:]
		if len(a.pending) == 0 {
			a.pending = nil
		}
		a.pmu.Unlock()
	}
}

func (a *Aggregator) sample() {
	a.smu.Lock()
	a.ring[a.ringPos] = [2]int64{a.received.Load(), a.rowsStored.Load()}
	a.ringPos = (a.ringPos + 1) % len(a.ring)
	a.smu.Unlock()
}

func (a *Aggregator) Stats() Stats {
	a.mu.Lock()
	open := len(a.groups)
	a.mu.Unlock()
	a.pmu.Lock()
	pend := len(a.pending)
	a.pmu.Unlock()
	a.smu.Lock()
	newest := a.ring[(a.ringPos+len(a.ring)-1)%len(a.ring)]
	oldest := a.ring[a.ringPos]
	lastErr := a.lastErr
	a.smu.Unlock()
	secs := float64((len(a.ring) - 1) * 5)
	recv := float64(newest[0]-oldest[0]) / secs
	rows := float64(newest[1]-oldest[1]) / secs * 60
	if oldest[0] == 0 && oldest[1] == 0 { // ainda não tem um minuto de amostras
		recv, rows = 0, 0
	}
	if recv < 0 {
		recv = 0
	}
	if rows < 0 {
		rows = 0
	}
	a.pauseMu.Lock()
	reason, since := a.pauseReason, a.pausedSince
	a.pauseMu.Unlock()
	s := Stats{
		Mode: a.Mode(), WindowMinutes: int(time.Duration(a.window.Load()) / time.Minute),
		Received: a.received.Load(), RowsStored: a.rowsStored.Load(), EventsStored: a.eventsStored.Load(),
		Ignored: a.ignored.Load(), Discarded: a.discarded.Load(), Lost: a.lost.Load(),
		OpenGroups: open, Pending: pend, RecvPerSec: recv, RowsPerMin: rows,
		Paused: a.paused.Load(), PauseReason: reason, LastError: lastErr,
	}
	if !since.IsZero() {
		s.PausedSince = since.UTC().Format(time.RFC3339)
	}
	return s
}

// ---------- pendências no desligamento ----------

func (a *Aggregator) spillPending() {
	a.pmu.Lock()
	rows := a.pending
	a.pending = nil
	a.pmu.Unlock()
	if len(rows) == 0 {
		return
	}
	f, err := os.OpenFile(a.spoolPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("nat: PERDA de %d grupos: banco fora e não consegui gravar %s: %v", len(rows), a.spoolPath, err)
		return
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, r := range rows {
		_ = enc.Encode(r)
	}
	if err := w.Flush(); err == nil {
		f.Sync()
	}
	log.Printf("nat: %d grupos guardados em %s (gravados na próxima subida)", len(rows), a.spoolPath)
}

func (a *Aggregator) replaySpool() {
	work := a.spoolPath + ".processando"
	// sobrou de uma releitura interrompida: lê primeiro; depois o arquivo novo
	for _, path := range []string{work, a.spoolPath} {
		if path == a.spoolPath {
			if err := os.Rename(a.spoolPath, work); err != nil {
				return
			}
		}
		a.replayFile(work)
	}
}

func (a *Aggregator) replayFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	var rows []Row
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var r Row
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.Private.IsValid() && r.Public.IsValid() {
			rows = append(rows, r)
		}
	}
	f.Close()
	a.enqueue(rows)
	os.Remove(path)
	if len(rows) > 0 {
		log.Printf("nat: %d grupos pendentes do último desligamento devolvidos para gravação", len(rows))
	}
}
