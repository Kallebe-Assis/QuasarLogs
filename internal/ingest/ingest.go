// Package ingest recebe do rsyslog (TCP local, uma linha JSON por mensagem), aplica a
// whitelist e grava em lote no PostgreSQL com COPY.
//
// Se o banco ficar lento ou fora do ar, o ingestor para de ler o socket; o rsyslog então
// segura as mensagens na fila dele (memória + disco) e nada se perde.
package ingest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Kallebe-Assis/QuasarLogs/internal/nat"
)

const (
	batchSize     = 2000
	flushInterval = time.Second
	queueSize     = 4000 // pequena de propósito: o acúmulo fica na fila em disco do rsyslog
	maxMsgLen     = 8192
)

// wire é o formato que o template do rsyslog produz (todos os campos como texto).
type wire struct {
	IP   string `json:"ip"`
	Host string `json:"host"`
	TS   string `json:"ts"`  // timereported (relógio do equipamento)
	RTS  string `json:"rts"` // timegenerated (chegada no rsyslog)
	Fac  string `json:"fac"`
	Sev  string `json:"sev"`
	App  string `json:"app"`
	Msg  string `json:"msg"`
}

type record struct {
	received time.Time
	reported *time.Time
	deviceID *int32
	ip       netip.Addr
	host     string
	fac, sev int16
	program  string
	msg      string
}

type statKey struct {
	hour time.Time
	dev  int32
	sev  int16
}

type unknownInfo struct {
	first, last time.Time
	hits        int64
	host, msg   string
}

type seenInfo struct {
	at   time.Time
	host string
}

// Stats são contadores desde o início do processo.
type Stats struct {
	Received       int64   `json:"received"`
	Stored         int64   `json:"stored"`
	DroppedUnknown int64   `json:"dropped_unknown"`
	ParseErrors    int64   `json:"parse_errors"`
	QueueLen       int     `json:"queue_len"`
	RatePerSec     float64 `json:"rate_per_sec"`
	Connections    int64   `json:"connections"`
	LastFlushError string  `json:"last_flush_error,omitempty"`
	StartedAt      string  `json:"started_at"`
}

type Ingester struct {
	reloadMu  sync.Mutex // recargas da whitelist em fila: uma leitura antiga nunca sobrescreve uma mais nova
	pool      *pgxpool.Pool
	addr      string
	spoolPath string      // pendências gravadas em disco quando o banco está fora no desligamento
	stopping  atomic.Bool // desligando: não insistir para sempre no banco

	nat *nat.Aggregator // agrupa os logs de NAT por conexão (nil = desligado)

	whitelist        atomic.Pointer[map[netip.Addr]int32]
	whitelistEnabled atomic.Bool

	queue chan record

	received, stored, dropped, parseErr, conns atomic.Int64
	started                                    time.Time

	mu       sync.Mutex // protege os mapas abaixo
	stats    map[statKey]int64
	unknown  map[netip.Addr]*unknownInfo
	seen     map[int32]seenInfo
	lastErr  string
	rateRing [13]int64 // amostras de "stored" a cada 5 s
	ratePos  int
}

func New(pool *pgxpool.Pool, addr, dataDir string) *Ingester {
	in := &Ingester{
		pool:      pool,
		addr:      addr,
		spoolPath: filepath.Join(dataDir, "ingest-pendentes.jsonl"),
		queue:     make(chan record, queueSize),
		stats:     map[statKey]int64{},
		unknown:   map[netip.Addr]*unknownInfo{},
		seen:      map[int32]seenInfo{},
		started:   time.Now(),
	}
	empty := map[netip.Addr]int32{}
	in.whitelist.Store(&empty)
	in.whitelistEnabled.Store(true)
	return in
}

func (in *Ingester) SetWhitelistEnabled(v bool) { in.whitelistEnabled.Store(v) }

// SetNat liga o agrupamento de NAT (chamar antes de Run).
func (in *Ingester) SetNat(a *nat.Aggregator) { in.nat = a }

// ReloadWhitelist relê do banco os equipamentos ativos.
func (in *Ingester) ReloadWhitelist(ctx context.Context) error {
	in.reloadMu.Lock()
	defer in.reloadMu.Unlock()
	// o pedido HTTP que mandou recarregar pode terminar antes: a recarga não pode ser cancelada no meio
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// IPs extras primeiro: se o mesmo IP for o principal de outro equipamento, o principal vale.
	rows, err := in.pool.Query(ctx, `SELECT x.device_id, x.ip, 0 AS pri FROM device_ips x JOIN devices d ON d.id = x.device_id WHERE d.enabled
		UNION ALL SELECT id, ip, 1 FROM devices WHERE enabled ORDER BY pri`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[netip.Addr]int32{}
	for rows.Next() {
		var id int32
		var p netip.Prefix
		var pri int
		if err := rows.Scan(&id, &p, &pri); err != nil {
			return err
		}
		m[p.Addr().Unmap()] = id
	}
	if err := rows.Err(); err != nil {
		return err
	}
	in.whitelist.Store(&m)

	// o que já está autorizado sai da contagem de desconhecidos em memória
	in.mu.Lock()
	for ip := range in.unknown {
		if _, ok := m[ip]; ok {
			delete(in.unknown, ip)
		}
	}
	in.mu.Unlock()
	// e da tabela: limpa sobras de quem foi cadastrado (inclusive desativado) enquanto ainda chegavam logs
	if _, err := in.pool.Exec(ctx, `DELETE FROM unknown_sources u WHERE EXISTS (SELECT 1 FROM devices d WHERE d.ip = u.ip)
		OR EXISTS (SELECT 1 FROM device_ips x WHERE x.ip = u.ip)`); err != nil {
		log.Printf("ingest: limpeza de desconhecidos: %v", err)
	}
	return nil
}

// DeviceIDFor devolve o id do equipamento autorizado com esse IP (usado também pelos testes).
func (in *Ingester) DeviceIDFor(ip netip.Addr) (int32, bool) {
	m := *in.whitelist.Load()
	id, ok := m[ip.Unmap()]
	return id, ok
}

func (in *Ingester) Stats() Stats {
	in.mu.Lock()
	defer in.mu.Unlock()
	// taxa = diferença entre a amostra mais nova e a mais antiga do anel
	newest := in.rateRing[(in.ratePos+len(in.rateRing)-1)%len(in.rateRing)]
	oldest := in.rateRing[in.ratePos]
	rate := float64(newest-oldest) / float64((len(in.rateRing)-1)*5)
	if rate < 0 {
		rate = 0
	}
	return Stats{
		Received:       in.received.Load(),
		Stored:         in.stored.Load(),
		DroppedUnknown: in.dropped.Load(),
		ParseErrors:    in.parseErr.Load(),
		QueueLen:       len(in.queue),
		RatePerSec:     rate,
		Connections:    in.conns.Load(),
		LastFlushError: in.lastErr,
		StartedAt:      in.started.Format(time.RFC3339),
	}
}

// Run escuta o socket e grava até o contexto acabar; na saída grava o que estiver na fila.
func (in *Ingester) Run(ctx context.Context) error {
	if err := in.ReloadWhitelist(ctx); err != nil {
		log.Printf("ingest: whitelist: %v", err)
	}
	ln, err := net.Listen("tcp", in.addr)
	if err != nil {
		return err
	}
	log.Printf("ingest: aguardando o rsyslog em %s", in.addr)

	var wg sync.WaitGroup
	writerDone := make(chan struct{})
	go func() { in.writer(); close(writerDone) }()
	go in.background(ctx)

	go func() {
		<-ctx.Done()
		in.stopping.Store(true)
		ln.Close()
	}()
	wg.Add(1)
	go func() { defer wg.Done(); in.replaySpool() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			log.Printf("ingest: accept: %v", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			in.handle(ctx, c)
		}()
	}
	wg.Wait()
	close(in.queue)
	<-writerDone
	in.flushAux(context.Background())
	return nil
}

func (in *Ingester) handle(ctx context.Context, c net.Conn) {
	in.conns.Add(1)
	defer in.conns.Add(-1)
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.SetReadDeadline(time.Now()) })
	defer stop()
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		in.received.Add(1)
		var w wire
		if err := json.Unmarshal(line, &w); err != nil {
			in.parseErr.Add(1)
			continue
		}
		in.accept(w)
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		log.Printf("ingest: conexão do rsyslog encerrada: %v", err)
	}
}

func (in *Ingester) accept(w wire) {
	ip, err := netip.ParseAddr(strings.TrimSpace(w.IP))
	if err != nil {
		in.parseErr.Add(1)
		return
	}
	ip = ip.Unmap()
	now := time.Now().UTC()
	msg := clean(strings.TrimSpace(w.Msg), maxMsgLen)
	host := clean(w.Host, 255)

	devID, ok := (*in.whitelist.Load())[ip]
	if !ok && in.whitelistEnabled.Load() {
		in.dropped.Add(1)
		in.mu.Lock()
		u := in.unknown[ip]
		if u == nil {
			if len(in.unknown) > 10000 { // proteção contra varredura de IPs
				in.mu.Unlock()
				return
			}
			u = &unknownInfo{first: now}
			in.unknown[ip] = u
		}
		u.last, u.host, u.msg = now, host, clean(msg, 500)
		u.hits++
		in.mu.Unlock()
		return
	}

	r := record{received: parseTime(w.RTS, now), ip: ip, host: host, msg: msg, program: clean(w.App, 128)}
	if r.received.After(now.Add(time.Minute)) || r.received.Before(now.Add(-7*24*time.Hour)) {
		r.received = now
	}
	if t := parseTime(w.TS, time.Time{}); !t.IsZero() {
		r.reported = &t
	}
	r.fac = parseSmall(w.Fac, 1, 23)
	r.sev = parseSmall(w.Sev, 6, 7)
	if ok {
		id := devID
		r.deviceID = &id
	}
	// NAT por conexão (CGNAT): vai agrupado para nat_sessions em vez de uma linha por conexão em logs
	if in.nat != nil {
		dev := int32(0)
		if ok {
			dev = devID
		}
		if in.nat.Handle(dev, ip, r.received, msg) {
			if ok {
				in.mu.Lock()
				if s, has := in.seen[dev]; !has || r.received.After(s.at) {
					in.seen[dev] = seenInfo{at: r.received, host: host}
				}
				in.mu.Unlock()
			}
			return
		}
	}
	in.queue <- r // bloqueia se a fila encher: o rsyslog segura o resto
}

func (in *Ingester) writer() {
	batch := make([]record, 0, batchSize)
	t := time.NewTicker(flushInterval)
	defer t.Stop()
	for {
		select {
		case r, ok := <-in.queue:
			if !ok {
				in.flush(batch)
				return
			}
			batch = append(batch, r)
			if len(batch) >= batchSize {
				in.flush(batch)
				batch = batch[:0]
			}
		case <-t.C:
			if len(batch) > 0 {
				in.flush(batch)
				batch = batch[:0]
			}
		}
	}
}

var logColumns = []string{"received_at", "reported_at", "device_id", "source_ip", "hostname", "facility", "severity", "program", "message"}

// flush grava o lote; se der erro, tenta de novo até conseguir (a fila segura a entrada).
func (in *Ingester) flush(batch []record) {
	if len(batch) == 0 {
		return
	}
	delay := time.Second
	attempt := 0
	for {
		attempt++
		timeout := 60 * time.Second
		if in.stopping.Load() {
			timeout = 5 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		_, err := in.pool.CopyFrom(ctx, pgx.Identifier{"logs"}, logColumns, pgx.CopyFromSlice(len(batch), func(i int) ([]any, error) {
			r := batch[i]
			return []any{r.received, r.reported, r.deviceID, netip.PrefixFrom(r.ip, r.ip.BitLen()), r.host, r.fac, r.sev, r.program, r.msg}, nil
		}))
		cancel()
		if err == nil {
			break
		}
		in.mu.Lock()
		in.lastErr = time.Now().Format("02/01 15:04:05") + " " + err.Error()
		in.mu.Unlock()
		// encerrando: não dá tempo de insistir; o lote vai para o arquivo e é gravado quando o serviço voltar
		if in.stopping.Load() {
			in.spill(batch, err)
			return
		}
		log.Printf("ingest: falha ao gravar %d logs: %v (tentando de novo em %s)", len(batch), err, delay)
		time.Sleep(delay)
		if delay < 30*time.Second {
			delay *= 2
		}
	}
	in.stored.Add(int64(len(batch)))

	in.mu.Lock()
	in.lastErr = ""
	for _, r := range batch {
		dev := int32(0)
		if r.deviceID != nil {
			dev = *r.deviceID
			if s, ok := in.seen[dev]; !ok || r.received.After(s.at) {
				in.seen[dev] = seenInfo{at: r.received, host: r.host}
			}
		}
		in.stats[statKey{hour: r.received.Truncate(time.Hour), dev: dev, sev: r.sev}]++
	}
	in.mu.Unlock()
}

// background grava contadores, "visto por último" e IPs desconhecidos a cada 10 s,
// mede a taxa e relê a whitelist a cada minuto (garantia caso algum aviso se perca).
func (in *Ingester) background(ctx context.Context) {
	aux := time.NewTicker(10 * time.Second)
	rate := time.NewTicker(5 * time.Second)
	wl := time.NewTicker(time.Minute)
	defer aux.Stop()
	defer rate.Stop()
	defer wl.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-rate.C:
			in.mu.Lock()
			in.rateRing[in.ratePos] = in.stored.Load()
			in.ratePos = (in.ratePos + 1) % len(in.rateRing)
			in.mu.Unlock()
		case <-aux.C:
			in.flushAux(ctx)
		case <-wl.C:
			if err := in.ReloadWhitelist(ctx); err != nil {
				log.Printf("ingest: whitelist: %v", err)
			}
		}
	}
}

func (in *Ingester) flushAux(ctx context.Context) {
	in.mu.Lock()
	stats, unknown, seen := in.stats, in.unknown, in.seen
	in.stats, in.unknown, in.seen = map[statKey]int64{}, map[netip.Addr]*unknownInfo{}, map[int32]seenInfo{}
	in.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	b := &pgx.Batch{}
	for k, n := range stats {
		b.Queue(`INSERT INTO log_stats_hourly(hour, device_id, severity, count) VALUES($1,$2,$3,$4)
			ON CONFLICT (hour, device_id, severity) DO UPDATE SET count = log_stats_hourly.count + EXCLUDED.count`,
			k.hour, k.dev, k.sev, n)
	}
	for id, s := range seen {
		if id == 0 {
			continue
		}
		b.Queue(`UPDATE devices SET last_log_at = GREATEST(COALESCE(last_log_at, $2), $2), last_hostname = $3 WHERE id = $1`, id, s.at, s.host)
	}
	for ip, u := range unknown {
		// IP que virou equipamento cadastrado (aprovado agora há pouco, ou desativado) não volta para os desconhecidos
		b.Queue(`INSERT INTO unknown_sources(ip, first_seen, last_seen, hits, last_hostname, last_message)
			SELECT $1::inet, $2::timestamptz, $3::timestamptz, $4::bigint, $5::text, $6::text
			WHERE NOT EXISTS (SELECT 1 FROM devices WHERE ip = $1::inet) AND NOT EXISTS (SELECT 1 FROM device_ips WHERE ip = $1::inet)
			ON CONFLICT (ip) DO UPDATE SET last_seen=EXCLUDED.last_seen, hits=unknown_sources.hits+EXCLUDED.hits,
			last_hostname=EXCLUDED.last_hostname, last_message=EXCLUDED.last_message`,
			netip.PrefixFrom(ip, ip.BitLen()), u.first, u.last, u.hits, u.host, u.msg)
	}
	if b.Len() == 0 {
		return
	}
	if err := in.pool.SendBatch(ctx, b).Close(); err != nil {
		log.Printf("ingest: contadores: %v", err)
		// devolve tudo para tentar na próxima rodada
		in.mu.Lock()
		for k, n := range stats {
			in.stats[k] += n
		}
		for id, s := range seen {
			if cur, ok := in.seen[id]; !ok || s.at.After(cur.at) {
				in.seen[id] = s
			}
		}
		for ip, u := range unknown {
			if cur := in.unknown[ip]; cur != nil {
				cur.hits += u.hits
				if u.first.Before(cur.first) {
					cur.first = u.first
				}
			} else {
				in.unknown[ip] = u
			}
		}
		in.mu.Unlock()
	}
}

func parseTime(s string, def time.Time) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return def
}

func parseSmall(s string, def, max int16) int16 {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 || n > int(max) {
		return def
	}
	return int16(n)
}

// clean tira NUL (o PostgreSQL não aceita em text), conserta UTF-8 inválido e corta o tamanho.
func clean(s string, max int) string {
	if strings.IndexByte(s, 0) >= 0 {
		s = strings.ReplaceAll(s, "\x00", "")
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	if len(s) > max {
		s = s[:max]
		for !utf8.ValidString(s) && len(s) > 0 {
			s = s[:len(s)-1]
		}
	}
	return s
}

// spillRec é o formato do arquivo de pendências (uma linha JSON por log).
type spillRec struct {
	Received time.Time  `json:"r"`
	Reported *time.Time `json:"t,omitempty"`
	DeviceID *int32     `json:"d,omitempty"`
	IP       string     `json:"i"`
	Host     string     `json:"h"`
	Fac      int16      `json:"f"`
	Sev      int16      `json:"s"`
	Program  string     `json:"p"`
	Msg      string     `json:"m"`
}

// spill guarda em disco um lote que não pôde ir para o banco durante o desligamento.
// Na próxima subida, replaySpool devolve tudo para a fila.
func (in *Ingester) spill(batch []record, cause error) {
	f, err := os.OpenFile(in.spoolPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("ingest: PERDA de %d logs: banco fora (%v) e não consegui gravar %s: %v", len(batch), cause, in.spoolPath, err)
		return
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, r := range batch {
		_ = enc.Encode(spillRec{r.received, r.reported, r.deviceID, r.ip.String(), r.host, r.fac, r.sev, r.program, r.msg})
	}
	if err := w.Flush(); err == nil {
		err = f.Sync()
	}
	if err != nil {
		log.Printf("ingest: falha ao gravar pendências: %v", err)
		return
	}
	log.Printf("ingest: banco indisponível no desligamento; %d logs guardados em %s (serão gravados na próxima subida)", len(batch), in.spoolPath)
}

// replaySpool devolve para a fila os logs guardados no último desligamento.
func (in *Ingester) replaySpool() {
	work := in.spoolPath + ".processando"
	if _, err := os.Stat(work); err == nil {
		// sobrou de uma releitura interrompida: junta de volta antes de recomeçar
		if b, err := os.ReadFile(work); err == nil {
			if g, err := os.OpenFile(in.spoolPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				g.Write(b)
				g.Close()
				os.Remove(work)
			}
		}
	}
	if _, err := os.Stat(in.spoolPath); err != nil {
		return
	}
	if err := os.Rename(in.spoolPath, work); err != nil {
		log.Printf("ingest: pendências: %v", err)
		return
	}
	f, err := os.Open(work)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	n := 0
	for sc.Scan() {
		var s spillRec
		if json.Unmarshal(sc.Bytes(), &s) != nil {
			continue
		}
		ip, err := netip.ParseAddr(s.IP)
		if err != nil {
			continue
		}
		in.queue <- record{received: s.Received, reported: s.Reported, deviceID: s.DeviceID, ip: ip, host: s.Host, fac: s.Fac, sev: s.Sev, program: s.Program, msg: s.Msg}
		n++
		if in.stopping.Load() {
			break // desligando de novo: o resto volta para o arquivo de pendências
		}
	}
	if in.stopping.Load() {
		// preserva o restante: junta o que não foi relido ao arquivo de pendências
		rest := []byte{}
		for sc.Scan() {
			rest = append(rest, sc.Bytes()...)
			rest = append(rest, '\n')
		}
		if len(rest) > 0 {
			if g, err := os.OpenFile(in.spoolPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				g.Write(rest)
				g.Close()
			}
		}
	}
	os.Remove(work)
	if n > 0 {
		log.Printf("ingest: %d logs pendentes do último desligamento devolvidos para gravação", n)
	}
}
