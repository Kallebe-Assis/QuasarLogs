package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/store"
)

// Contrato do webhook (detalhado em docs/WEBHOOK-NETQUASAR.md):
//
//	POST /api/v1/integrations/netquasar/devices
//	X-QL-Timestamp: <unix em segundos>
//	X-QL-Signature: sha256=<hex(HMAC-SHA256(segredo, timestamp + "." + corpo))>
//
//	{"event":"device.upsert", "device":{...}}
//	{"event":"device.delete", "external_ids":["123"]}
//	{"event":"devices.sync",  "devices":[{...}, ...]}   // lista completa dos ativos
type webhookBody struct {
	Event       string             `json:"event"`
	Device      *store.SyncDevice  `json:"device"`
	Devices     []store.SyncDevice `json:"devices"`
	ExternalIDs []string           `json:"external_ids"`
}

const webhookTolerance = 5 * time.Minute

// verifyWebhook confere origem, assinatura, horário e repetição. Devolve o corpo lido.
func (s *Server) verifyWebhook(r *http.Request) ([]byte, int, error) {
	// Dois formatos de cabeçalho: o do Quasar Logs (X-QL-*) e o do webhook nativo do NetQuasar (X-NetQuasar-*).
	// A conta é a mesma: HMAC-SHA256(segredo, timestamp + "." + corpo).
	tsHeader, sigHeader := "X-QL-Timestamp", "X-QL-Signature"
	if isNativeNetQuasar(r) {
		tsHeader, sigHeader = "X-NetQuasar-Timestamp", "X-NetQuasar-Signature"
	}
	cfg := s.Settings.Get().NetQuasar
	if !cfg.Enabled {
		return nil, 403, errors.New("integração com o NetQuasar desativada")
	}
	if len(cfg.AllowedIPs) > 0 {
		ip, err := netip.ParseAddr(s.clientIP(r))
		allowed := false
		if err == nil {
			ip = ip.Unmap()
			for _, a := range cfg.AllowedIPs {
				if p, err := netip.ParsePrefix(a); err == nil && p.Contains(ip) {
					allowed = true
				} else if x, err := netip.ParseAddr(a); err == nil && x == ip {
					allowed = true
				}
			}
		}
		if !allowed {
			return nil, 403, errors.New("origem não autorizada: " + s.clientIP(r))
		}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
	if err != nil {
		return nil, 400, err
	}
	tsStr := r.Header.Get(tsHeader)
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return nil, 401, errors.New("cabeçalho " + tsHeader + " ausente ou inválido")
	}
	if d := time.Since(time.Unix(ts, 0)); d > webhookTolerance || d < -webhookTolerance {
		return nil, 401, errors.New("horário fora da tolerância de 5 minutos (confira o NTP dos dois servidores)")
	}
	sig := strings.TrimPrefix(strings.TrimSpace(r.Header.Get(sigHeader)), "sha256=")
	if sig == "" && isNativeNetQuasar(r) {
		return nil, 401, errors.New("o NetQuasar mandou sem assinatura: preencha no webhook de equipamentos de lá o segredo deste Quasar Logs")
	}
	got, err := hex.DecodeString(sig)
	if err != nil || len(got) != sha256.Size {
		return nil, 401, errors.New("cabeçalho " + sigHeader + " ausente ou inválido")
	}
	mac := hmac.New(sha256.New, []byte(cfg.Secret))
	mac.Write([]byte(tsStr + "."))
	mac.Write(body)
	if !hmac.Equal(got, mac.Sum(nil)) {
		return nil, 401, errors.New("assinatura inválida (confira o segredo cadastrado no NetQuasar)")
	}
	// a mesma assinatura não vale duas vezes
	s.nonceMu.Lock()
	defer s.nonceMu.Unlock()
	now := time.Now()
	for k, t := range s.nonces {
		if now.Sub(t) > 2*webhookTolerance {
			delete(s.nonces, k)
		}
	}
	key := hex.EncodeToString(got) // normalizado: maiúsculas/minúsculas não viram outra chave
	if _, dup := s.nonces[key]; dup {
		return nil, 409, errors.New("requisição repetida")
	}
	s.nonces[key] = now
	return body, 200, nil
}

func (s *Server) netquasarPing(w http.ResponseWriter, r *http.Request) {
	if _, code, err := s.verifyWebhook(r); err != nil {
		s.Store.LogWebhook(r.Context(), "ping", false, 0, err.Error(), s.clientIP(r))
		writeErr(w, code, err.Error())
		return
	}
	s.Store.LogWebhook(r.Context(), "ping", true, 0, "", s.clientIP(r))
	writeJSON(w, 200, map[string]any{"ok": true, "system": "quasar-logs", "time": time.Now().UTC()})
}

func (s *Server) netquasarDevices(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	body, code, err := s.verifyWebhook(r)
	if err != nil {
		s.Store.LogWebhook(r.Context(), "", false, 0, err.Error(), ip)
		writeErr(w, code, err.Error())
		return
	}
	if isNativeNetQuasar(r) {
		s.netquasarNative(w, r, body, ip)
		return
	}
	var in webhookBody
	if err := json.Unmarshal(body, &in); err != nil {
		s.Store.LogWebhook(r.Context(), "", false, 0, "JSON inválido", ip)
		writeErr(w, 400, "JSON inválido: "+err.Error())
		return
	}
	cfg := s.Settings.Get().NetQuasar
	var res store.SyncResult
	count := 0
	switch in.Event {
	case "device.upsert":
		list := in.Devices
		if in.Device != nil {
			list = append(list, *in.Device)
		}
		count = len(list)
		res, err = s.Store.UpsertFromNetQuasar(r.Context(), list, false, false)
	case "devices.sync":
		count = len(in.Devices)
		res, err = s.Store.UpsertFromNetQuasar(r.Context(), in.Devices, true, cfg.DisableMissingSync)
	case "device.delete":
		ids := in.ExternalIDs
		if in.Device != nil && in.Device.ExternalID != "" {
			ids = append(ids, in.Device.ExternalID)
		}
		count = len(ids)
		res.Errors = []string{}
		res.Disabled, err = s.Store.DisableFromNetQuasar(r.Context(), ids)
	default:
		s.Store.LogWebhook(r.Context(), in.Event, false, 0, "evento desconhecido", ip)
		writeErr(w, 400, "evento desconhecido: use device.upsert, device.delete ou devices.sync")
		return
	}
	if err != nil {
		s.Store.LogWebhook(r.Context(), in.Event, false, count, err.Error(), ip)
		serverErr(w, err)
		return
	}
	s.Ingest.ReloadWhitelist(r.Context())
	s.Store.LogWebhook(r.Context(), in.Event, len(res.Errors) == 0, count, summarize(res), ip)
	writeJSON(w, 200, res)
}

// ---------------- webhook nativo do NetQuasar ----------------
//
// O NetQuasar (Integrações → Webhook de equipamentos) manda o cadastro completo de cada equipamento no formato
// dele (docs/WEBHOOK-EQUIPAMENTOS.md no NetQuasar). Basta cadastrar lá a URL e o segredo do Quasar Logs.
//
//	device.created / device.updated → cria/atualiza (operational_mode «Ativo» = na whitelist; os outros saem)
//	device.deleted                  → desativa (o histórico de logs continua)
//	devices.sync                    → lotes de 200 com o mesmo sync_id; no último (last_page) desativa quem não veio
//	webhook.test                    → só confirma (aparece em Últimos recebimentos)

// isNativeNetQuasar: o NetQuasar sempre manda X-NetQuasar-Event/Timestamp; a assinatura só vai quando o webhook
// lá tem segredo — por isso não dá para depender só dela (sem segredo, o erro diria «X-QL-Timestamp ausente»).
func isNativeNetQuasar(r *http.Request) bool {
	return r.Header.Get("X-NetQuasar-Signature") != "" || r.Header.Get("X-NetQuasar-Event") != "" ||
		r.Header.Get("X-NetQuasar-Timestamp") != ""
}

type nativeBody struct {
	Event    string           `json:"event"`
	Device   *store.NQDevice  `json:"device"`
	Devices  []store.NQDevice `json:"devices"`
	SyncID   string           `json:"sync_id"`
	Page     int              `json:"page"`
	Pages    int              `json:"pages"`
	LastPage bool             `json:"last_page"`
}

func (s *Server) netquasarNative(w http.ResponseWriter, r *http.Request, body []byte, ip string) {
	var in nativeBody
	if err := json.Unmarshal(body, &in); err != nil {
		s.Store.LogWebhook(r.Context(), "", false, 0, "JSON inválido", ip)
		writeErr(w, 400, "JSON inválido: "+err.Error())
		return
	}
	if in.Event == "" {
		in.Event = r.Header.Get("X-NetQuasar-Event")
	}
	cfg := s.Settings.Get().NetQuasar
	var res store.SyncResult
	var err error
	count := 0
	event := in.Event
	switch in.Event {
	case "webhook.test":
		s.Store.LogWebhook(r.Context(), "webhook.test", true, 0, "", ip)
		writeJSON(w, 200, map[string]any{"ok": true, "system": "quasar-logs", "message": "Quasar Logs recebeu o teste do webhook.", "time": time.Now().UTC()})
		return
	case "device.created", "device.updated":
		if in.Device == nil {
			s.Store.LogWebhook(r.Context(), in.Event, false, 0, "sem o campo device", ip)
			writeErr(w, 400, "sem o campo device")
			return
		}
		count = 1
		res, err = s.Store.UpsertFromNetQuasar(r.Context(), []store.SyncDevice{in.Device.ToSync()}, false, false)
	case "device.deleted":
		if in.Device == nil || in.Device.ID == "" {
			s.Store.LogWebhook(r.Context(), in.Event, false, 0, "sem o campo device.id", ip)
			writeErr(w, 400, "sem o campo device.id")
			return
		}
		count = 1
		res.Errors = []string{}
		res.Disabled, err = s.Store.DisableFromNetQuasar(r.Context(), []string{in.Device.ID})
	case "devices.sync":
		list := make([]store.SyncDevice, 0, len(in.Devices))
		for _, d := range in.Devices {
			list = append(list, d.ToSync())
		}
		count = len(list)
		if in.Pages > 0 {
			event = "devices.sync " + strconv.Itoa(in.Page) + "/" + strconv.Itoa(in.Pages)
		}
		if in.SyncID == "" { // sem sync_id: trata como lista completa num lote só
			res, err = s.Store.UpsertFromNetQuasar(r.Context(), list, true, cfg.DisableMissingSync)
		} else {
			complete := s.syncPages.mark(in.SyncID, in.Page, in.Pages, in.LastPage)
			res, err = s.Store.SyncPageFromNetQuasar(r.Context(), list, in.SyncID, complete, cfg.DisableMissingSync)
			if in.LastPage && !complete {
				res.Errors = append(res.Errors, "faltou algum lote desta sincronização: ninguém foi desativado")
			}
		}
	default:
		// evento novo do NetQuasar que o Quasar Logs ainda não usa: responde 200 para não gerar novas tentativas
		s.Store.LogWebhook(r.Context(), in.Event, true, 0, "evento ignorado (não usado pelo Quasar Logs)", ip)
		writeJSON(w, 200, map[string]any{"ok": true, "ignored": true})
		return
	}
	if err != nil {
		s.Store.LogWebhook(r.Context(), event, false, count, err.Error(), ip)
		serverErr(w, err)
		return
	}
	s.Ingest.ReloadWhitelist(r.Context())
	s.Store.LogWebhook(r.Context(), event, len(res.Errors) == 0, count, summarize(res), ip)
	writeJSON(w, 200, res)
}

// summarize: texto curto para o histórico (erros e, se houver, quantos vieram sem IP).
func summarize(res store.SyncResult) string {
	parts := []string{}
	if res.Skipped > 0 {
		parts = append(parts, strconv.Itoa(res.Skipped)+" sem IP (ignorados)")
	}
	parts = append(parts, res.Errors...)
	return strings.Join(parts, "; ")
}

// syncTracker lembra quais lotes de cada sync_id chegaram (a fila do NetQuasar fica só em memória e pode perder
// entregas). Só com todos os lotes o último pode desativar quem não veio.
type syncTracker struct {
	mu    sync.Mutex
	pages map[string]*syncSeen
}

type syncSeen struct {
	got  map[int]bool
	seen time.Time
}

func (t *syncTracker) mark(id string, page, pages int, last bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pages == nil {
		t.pages = map[string]*syncSeen{}
	}
	for k, v := range t.pages { // esquece sincronizações antigas
		if time.Since(v.seen) > 2*time.Hour {
			delete(t.pages, k)
		}
	}
	e := t.pages[id]
	if e == nil {
		e = &syncSeen{got: map[int]bool{}}
		t.pages[id] = e
	}
	e.seen = time.Now()
	e.got[page] = true
	if !last {
		return false
	}
	if pages <= 0 { // remetente antigo, sem total de lotes: não dá para conferir
		return true
	}
	for p := 1; p <= pages; p++ {
		if !e.got[p] {
			return false
		}
	}
	delete(t.pages, id)
	return true
}
