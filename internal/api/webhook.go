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
	tsStr := r.Header.Get("X-QL-Timestamp")
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return nil, 401, errors.New("cabeçalho X-QL-Timestamp ausente ou inválido")
	}
	if d := time.Since(time.Unix(ts, 0)); d > webhookTolerance || d < -webhookTolerance {
		return nil, 401, errors.New("horário fora da tolerância de 5 minutos (confira o NTP dos dois servidores)")
	}
	sig := strings.TrimPrefix(strings.TrimSpace(r.Header.Get("X-QL-Signature")), "sha256=")
	got, err := hex.DecodeString(sig)
	if err != nil || len(got) != sha256.Size {
		return nil, 401, errors.New("cabeçalho X-QL-Signature ausente ou inválido")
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
	errText := strings.Join(res.Errors, "; ")
	s.Store.LogWebhook(r.Context(), in.Event, len(res.Errors) == 0, count, errText, ip)
	writeJSON(w, 200, res)
}
