# Webhook NetQuasar → Quasar Logs

O NetQuasar é a fonte única dos cadastros. Quando um equipamento é criado, alterado, desativado ou apagado no
NetQuasar, ele avisa o Quasar Logs, que mantém a tabela de equipamentos (e com ela a **whitelist** de coleta).

Os dados para cadastrar no NetQuasar ficam em **Quasar Logs > Configurações > Integração NetQuasar**:
a URL do webhook e o segredo de assinatura.

## Requisição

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

## Eventos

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
(sai da whitelist; o histórico de logs continua). `type`: `olt`, `mikrotik`, `roteador`, `switch`, `servidor`
ou `outro`.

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

## Resposta

`200`:

```json
{ "created": 1, "updated": 3, "disabled": 0, "deleted": 0, "errors": [] }
```

Erros por equipamento (ex.: IP inválido ou já usado por outro) vêm em `errors` sem derrubar os demais.
Códigos: `401` assinatura/horário inválido, `403` integração desligada ou origem não permitida,
`409` requisição repetida, `400` JSON ou evento inválido.

## Teste de conexão

`POST {URL_PUBLICA}/api/v1/integrations/netquasar/ping` com corpo `{}` e a mesma assinatura → `{"ok":true,...}`.
Cada chamada aparece em *Integração NetQuasar > Últimos recebimentos*.

## Exemplo em Go (lado do NetQuasar)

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

## Exemplo com curl

```bash
SECRET='qls_...'; URL='http://10.0.0.50/api/v1/integrations/netquasar/devices'
BODY='{"event":"device.upsert","device":{"external_id":"1","name":"Teste","ipv4":"10.0.0.2","status":"active"}}'
TS=$(date +%s)
SIG=$(printf '%s.%s' "$TS" "$BODY" | openssl dgst -sha256 -hmac "$SECRET" -hex | awk '{print $NF}')
curl -sS -X POST "$URL" -H 'Content-Type: application/json' -H "X-QL-Timestamp: $TS" -H "X-QL-Signature: sha256=$SIG" -d "$BODY"
```
