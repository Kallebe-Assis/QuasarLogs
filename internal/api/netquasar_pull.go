package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo"
	"github.com/Kallebe-Assis/QuasarLogs/internal/store"
)

// Importação puxada do NetQuasar, no mesmo formato do webhook nativo. Serve de garantia caso algum webhook se
// perca (o NetQuasar guarda a fila só na memória) e para a primeira carga sem precisar apertar «Sincronizar tudo».
//
//   - Padrão (sem chave de API): GET {netquasar_url}/api/v1/public/device-webhooks/export.json assinado com o
//     MESMO segredo do webhook (X-NetQuasar-Timestamp + X-NetQuasar-Signature = HMAC(segredo,
//     ts + ".GET /api/v1/public/device-webhooks/export.json")). O NetQuasar devolve só as categorias marcadas
//     naquele webhook, sem credenciais. Não precisa configurar mais nada além da URL do NetQuasar.
//   - Com chave de API (NETQUASAR_API_KEYS do NetQuasar): GET {netquasar_url}/api/v1/devices/export.json.
const pullSignedPath = "/api/v1/public/device-webhooks/export.json"

type exportBody struct {
	Total   int              `json:"total"`
	Devices []store.NQDevice `json:"devices"`
}

var errPullNotConfigured = errors.New("preencha a URL do NetQuasar em Integração NetQuasar")

// PullNetQuasar busca a lista completa e sincroniza. who vai para o histórico ("manual" ou "automático").
func (s *Server) PullNetQuasar(ctx context.Context, who string) (store.SyncResult, error) {
	cfg := s.Settings.Get().NetQuasar
	if cfg.NetQuasarURL == "" {
		return store.SyncResult{}, errPullNotConfigured
	}
	if !cfg.Enabled {
		return store.SyncResult{}, errors.New("integração com o NetQuasar desativada")
	}
	if !s.pullMu.TryLock() {
		return store.SyncResult{}, errors.New("já há uma importação em andamento")
	}
	defer s.pullMu.Unlock()
	event := "importação (" + who + ")"
	res, err := s.pull(ctx, cfg.NetQuasarURL, cfg.APIKey, cfg.Secret, cfg.DisableMissingSync)
	n := res.Created + res.Updated + res.Disabled + res.Skipped
	if err != nil {
		s.Store.LogWebhook(ctx, event, false, n, err.Error(), "NetQuasar")
		return res, err
	}
	s.Ingest.ReloadWhitelist(ctx)
	s.Store.LogWebhook(ctx, event, len(res.Errors) == 0, n, summarize(res), "NetQuasar")
	return res, nil
}

func (s *Server) pull(ctx context.Context, base, key, secret string, disableMissing bool) (store.SyncResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	path := pullSignedPath
	if key != "" {
		path = "/api/v1/devices/export.json"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return store.SyncResult{}, err
	}
	if key != "" {
		req.Header.Set("X-API-Key", key)
	} else {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts + ".GET " + pullSignedPath))
		req.Header.Set("X-NetQuasar-Timestamp", ts)
		req.Header.Set("X-NetQuasar-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "QuasarLogs/"+buildinfo.Version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return store.SyncResult{}, fmt.Errorf("não foi possível falar com o NetQuasar: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return store.SyncResult{}, err
	}
	switch {
	case (resp.StatusCode == 401 || resp.StatusCode == 403) && key != "":
		return store.SyncResult{}, fmt.Errorf("o NetQuasar recusou a chave de API (HTTP %d)", resp.StatusCode)
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return store.SyncResult{}, fmt.Errorf("o NetQuasar recusou a assinatura (HTTP %d): cadastre lá um webhook de equipamentos ativo com o segredo deste Quasar Logs e confira o NTP — %s",
			resp.StatusCode, trimText(string(raw), 160))
	case resp.StatusCode == 404:
		return store.SyncResult{}, errors.New("o NetQuasar não tem " + path + " (versão antiga? atualize o NetQuasar)")
	case resp.StatusCode/100 != 2:
		return store.SyncResult{}, fmt.Errorf("NetQuasar respondeu HTTP %d: %s", resp.StatusCode, trimText(string(raw), 200))
	}
	var body exportBody
	if err := json.Unmarshal(raw, &body); err != nil || body.Devices == nil {
		return store.SyncResult{}, errors.New("resposta do NetQuasar não é a lista de equipamentos (confira a URL)")
	}
	if len(body.Devices) == 0 {
		// lista vazia nunca desativa tudo (protege contra NetQuasar recém-instalado ou banco vazio por engano)
		disableMissing = false
	}
	list := make([]store.SyncDevice, 0, len(body.Devices))
	for _, d := range body.Devices {
		list = append(list, d.ToSync())
	}
	return s.Store.UpsertFromNetQuasar(ctx, list, true, disableMissing)
}

func trimText(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func (s *Server) netquasarPullNow(w http.ResponseWriter, r *http.Request) {
	res, err := s.PullNetQuasar(r.Context(), "manual")
	if err != nil {
		code := 502
		if errors.Is(err, errPullNotConfigured) {
			code = 400
		}
		writeErr(w, code, err.Error())
		return
	}
	s.record(r, "integracao.importou_netquasar", map[string]any{"criados": res.Created, "atualizados": res.Updated,
		"desativados": res.Disabled, "sem_ip": res.Skipped, "erros": len(res.Errors)})
	writeJSON(w, 200, res)
}

// RunNetQuasarPull puxa do NetQuasar a cada pull_hours (primeira vez 2 min depois de subir).
func (s *Server) RunNetQuasarPull(ctx context.Context) {
	next := time.Now().Add(2 * time.Minute)
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			cfg := s.Settings.Get().NetQuasar
			if cfg.PullHours <= 0 || cfg.NetQuasarURL == "" || !cfg.Enabled || now.Before(next) ||
				(s.License != nil && !s.License.Allowed()) { // licença bloqueada: não sincroniza
				continue
			}
			next = now.Add(time.Duration(cfg.PullHours) * time.Hour)
			if _, err := s.PullNetQuasar(ctx, "automático"); err != nil {
				log.Printf("netquasar: importação automática: %v", err)
				next = now.Add(30 * time.Minute) // falhou: tenta de novo em 30 min
			}
		}
	}
}
