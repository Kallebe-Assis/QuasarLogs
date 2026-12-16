# Webhook NetQuasar → Quasar Logs

O NetQuasar é a fonte única dos cadastros. Quando um equipamento é criado, alterado, desativado ou apagado no
NetQuasar, ele avisa o Quasar Logs, que mantém a tabela de equipamentos (e com ela a **whitelist** de coleta).

Os dados para cadastrar no NetQuasar ficam em **Quasar Logs > Configurações > Integração NetQuasar**:
a URL do webhook e o segredo de assinatura.

## Jeito recomendado: webhook nativo do NetQuasar

O NetQuasar já tem **Integrações → Webhook de equipamentos** (documentado no NetQuasar em
`docs/WEBHOOK-EQUIPAMENTOS.md`). O Quasar Logs entende esse formato direto, então **não precisa programar nada**:

1. No NetQuasar, crie um webhook «Quasar Logs» com a **URL do webhook** e o **segredo** desta tela.
2. Eventos: os 3 (cadastrado, alterado, excluído). Categorias: as que mandam syslog, ou nenhuma (= todas).
3. **Testar** (aparece aqui como `webhook.test`) e **Sincronizar tudo**.

O Quasar Logs reconhece o formato pelo cabeçalho `X-NetQuasar-Signature` (`sha256=` + HMAC-SHA256(segredo,
`X-NetQuasar-Timestamp` + "." + corpo)). Mesmas regras de horário (±5 min), repetição e origens permitidas.

| Evento do NetQuasar | O que o Quasar Logs faz |
|---|---|
| `device.created`, `device.updated` | cria/atualiza pelo `device.id` (vira `external_id`) |
| `device.deleted` | desativa (não apaga, para os logs antigos manterem o nome) |
| `devices.sync` | lotes de 200 com o mesmo `sync_id`; no lote com `last_page: true`, desativa os equipamentos do NetQuasar que não vieram em nenhum lote desse `sync_id` (se *desativar os que não vierem* estiver ligado) |
| `webhook.test` | só responde OK |
| qualquer outro | responde 200 e ignora (evento novo do NetQuasar não gera novas tentativas) |

Como cada campo é lido (`internal/store/netquasar.go`):

| NetQuasar | Quasar Logs |
|---|---|
| `id` | `external_id` |
| `description` | nome |
| `ip` | IP principal. Sem `ip`, o primeiro de `extra_ips` vira o principal. Sem nenhum IP o equipamento é ignorado (`skipped`) e, se já existia, desativado |
| `extra_ips[].ip` | IPs extras (tabela `device_ips`): também entram na whitelist e os logs deles ficam no mesmo equipamento. IP que já é o principal de outro equipamento é ignorado |
| `operational_mode` | só `Ativo` fica ativo; `Inativo`, `Manutenção`, `Reserva` saem da whitelist |
| `category` (+ marca) | OLT → `olt`; Mikrotik → `mikrotik`; Concentrador/roteador/BNG/borda → `roteador` (ou `mikrotik` se a marca for MikroTik); Switch → `switch`; Servidor/Máquina Virtual → `servidor`; categoria com Appliance/Firewall/CGNAT/UTM **ou marca** Hillstone, Fortinet/FortiGate, pfSense, OPNsense, Sophos, Palo Alto, Check Point, SonicWall, Juniper SRX, WatchGuard → `appliance`; resto (Rádio, Energia, Outros…) → `outro` |
| `brand` + `model` | fabricante |
| `pop.name`, `locality.name` | descrição «POP X · Localidade» |

Resposta: `{"created","updated","disabled","deleted","skipped","errors"}`.

### Puxar a lista do NetQuasar (garantia)

O NetQuasar guarda a fila de envios só na memória; se reiniciar, um envio pode se perder. Por isso o Quasar Logs
também **puxa** a lista completa (*Integração NetQuasar → URL do NetQuasar*, *Puxar a lista*: só pelo botão, 1, 6,
12 h ou 1×/dia; padrão 1×/dia; botão **Importar do NetQuasar agora**). Primeira vez 2 min depois de subir; se
falhar, tenta de novo em 30 min.

- Padrão: `GET {URL do NetQuasar}/api/v1/public/device-webhooks/export.json` assinado com o **mesmo segredo**
  (`X-NetQuasar-Timestamp` + `X-NetQuasar-Signature` = HMAC(segredo, ts + ".GET /api/v1/public/device-webhooks/export.json")).
  O NetQuasar aplica as categorias daquele webhook e nunca manda credenciais. Precisa de um webhook ativo lá com
  este segredo e de NetQuasar com essa rota (dezembro/2026 em diante).
- Alternativa: preencha a *Chave de API do NetQuasar* (uma das `NETQUASAR_API_KEYS`) e o Quasar Logs usa
  `GET /api/v1/devices/export.json` com `X-API-Key`.
- É uma sincronização completa (desativa os que não vierem, se a opção estiver ligada). Lista vazia nunca desativa
  nada. Cada importação aparece em *Últimos recebimentos* como «importação (manual|automático)».

## Formato próprio do Quasar Logs (para outros sistemas)

### Requisição

```
POST {URL_PUBLICA}/api/v1/integrations/netquasar/devices
Content-Type: application/json
X-QL-Timestamp: 1765890000
X-QL-Signature: sha256=3f1c...e9
```

- `X-QL-Timestamp`: horário Unix em segundos. Tolerância de ±5 minutos (os dois servidores precisam de NTP).
- `X-QL-Signature`: `sha256=` + hex de `HMAC-SHA256(segredo, X-QL-Timestamp + "." + corpo_bruto)`.
  O corpo assinado é exatamente o que vai no POST (mesmos bytes).
- A mesma assinatura não é aceita duas vezes (proteção contra repetição).
- Opcional: em *Origens permitidas* o Quasar Logs pode aceitar só o IP do NetQuasar.

### Eventos

### `device.upsert` — criou ou alterou (um ou vários)

```json
{
  "event": "device.upsert",
  "device": {
    "external_id": "123",
    "name": "OLT Centro",
    "ipv4": "10.0.0.2",
    "type": "olt",
    "vendor": "Huawei MA5800",
    "description": "POP Centro",
    "status": "active"
  }
}
```

Também aceita `"devices": [ ... ]` com vários. `status` diferente de `active`/`ativo` **desativa** o equipamento
(sai da whitelist; o histórico de logs continua). `type`: `olt`, `mikrotik`, `roteador`, `switch`, `servidor`,
`appliance` (firewall/CGNAT, ex.: Hillstone) ou `outro`.

O vínculo é pelo `external_id` (o id do equipamento no NetQuasar). Se não existir, mas o IP já estiver cadastrado
à mão no Quasar Logs, esse cadastro passa a ser gerenciado pelo NetQuasar.

### `device.delete` — apagado no NetQuasar

```json
{ "event": "device.delete", "external_ids": ["123", "456"] }
```

O equipamento é desativado (não apagado), para não perder o nome nos logs antigos.

### `devices.sync` — sincronização completa

```json
{ "event": "devices.sync", "devices": [ { ...todos os ativos... } ] }
```

Use ao configurar a integração e, por segurança, periodicamente (ex.: 1×/dia). Com a opção *desativar os que não
vierem na lista* ligada (padrão), equipamentos vindos do NetQuasar que não estão na lista são desativados.
Cadastros manuais nunca são afetados.

### Resposta

`200`:

```json
{ "created": 1, "updated": 3, "disabled": 0, "deleted": 0, "errors": [] }
```

Erros por equipamento (ex.: IP inválido ou já usado por outro) vêm em `errors` sem derrubar os demais.
Códigos: `401` assinatura/horário inválido, `403` integração desligada ou origem não permitida,
`409` requisição repetida, `400` JSON ou evento inválido.

### Teste de conexão

`POST {URL_PUBLICA}/api/v1/integrations/netquasar/ping` com corpo `{}` e a mesma assinatura → `{"ok":true,...}`.
Cada chamada aparece em *Integração NetQuasar > Últimos recebimentos*.

### Exemplo em Go (lado do NetQuasar)

```go
body, _ := json.Marshal(payload)
ts := strconv.FormatInt(time.Now().Unix(), 10)
mac := hmac.New(sha256.New, []byte(secret))
mac.Write([]byte(ts + "."))
mac.Write(body)
req, _ := http.NewRequest("POST", url, bytes.NewReader(body))
req.Header.Set("Content-Type", "application/json")
req.Header.Set("X-QL-Timestamp", ts)
req.Header.Set("X-QL-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
```

### Exemplo com curl

```bash
SECRET='qls_...'; URL='http://10.0.0.50/api/v1/integrations/netquasar/devices'
BODY='{"event":"device.upsert","device":{"external_id":"1","name":"Teste","ipv4":"10.0.0.2","status":"active"}}'
TS=$(date +%s)
SIG=$(printf '%s.%s' "$TS" "$BODY" | openssl dgst -sha256 -hmac "$SECRET" -hex | awk '{print $NF}')
curl -sS -X POST "$URL" -H 'Content-Type: application/json' -H "X-QL-Timestamp: $TS" -H "X-QL-Signature: sha256=$SIG" -d "$BODY"
```
