# Quasar Logs

Coleta, armazenamento e consulta de logs **Syslog** dos equipamentos de rede do provedor (OLTs, MikroTik,
roteadores, switches gerenciáveis), com whitelist de origens, retenção configurável e integração com o
**NetQuasar**. Faz parte da família Quasar (NetQuasar, Central NQ).

Feito para rodar num contêiner **LXC Debian 12** pequeno (1 vCPU, 2 GB de RAM, 50 GB de disco) e ser
configurado **pela interface**, quase sem linha de comando.

## Como funciona

```
equipamentos ──syslog UDP/TCP 514──▶ rsyslog ──JSON por TCP local (127.0.0.1:10514)──▶ quasarlogs ──COPY──▶ PostgreSQL
                                     (fila em disco: se o                (whitelist,            (tabela particionada
                                      quasarlogs parar, nada se perde)    lotes de 2000)          por dia)
NetQuasar ──webhook de equipamentos (HMAC)──▶ quasarlogs: cadastra/atualiza equipamentos ativos (+ IPs extras) = whitelist
quasarlogs ──puxa export.json (assinado, 1×/dia)──▶ NetQuasar (garantia se algum envio se perder)
navegador ──HTTP :7070──▶ quasarlogs: interface React embutida + API /api/v1
```

- **rsyslog** faz a recepção pesada (UDP/TCP, buffers, fila em disco). O arquivo dele
  (`/etc/rsyslog.d/10-quasarlogs.conf`) é **gerado pelo Quasar Logs** a partir de *Configurações > Coleta*.
- **quasarlogs** (um binário Go) aplica a whitelist em memória, grava em lote, mantém contadores por hora para o
  painel, serve a API e a interface.
- **PostgreSQL**: logs numa tabela particionada por dia. A retenção apaga dias inteiros (rápido e sem inchar o
  banco). Uma proteção de disco apaga os dias mais antigos antes do prazo se o disco passar do limite.
- As ações que precisam de root (aplicar config do rsyslog, trocar o IP) passam por um helper fechado
  (`/opt/quasarlogs/bin/ql-helper`) chamado via sudo. O serviço roda como o usuário `quasarlogs`.

## Instalar (no LXC Debian 12, como root)

1. No Proxmox, crie o contêiner com o template **Debian 12**: 1 vCPU, 2048 MB de RAM, 50 GB de disco, IP fixo.
2. Copie o pacote para o contêiner e instale:

```bash
tar -xzf quasarlogs-0.1.0-linux-amd64.tar.gz
cd quasarlogs-0.1.0-linux-amd64
bash instalar.sh               # interface na porta 7070  (ou: bash instalar.sh --porta 8080)
```

3. Abra `http://IP-DO-CONTÊINER` e crie o administrador (primeiro acesso).
4. Aponte o syslog dos equipamentos para o IP do contêiner, porta 514 (exemplos em *Equipamentos > Como
   configurar o equipamento*), e autorize-os em *Equipamentos* (ou deixe o NetQuasar sincronizar).

### Pela Central NQ (tela Projetos)

O mesmo padrão do NetQuasar: a cada push na `main`, o GitHub Actions (`.github/workflows/pacote.yml`) gera o
pacote e o anexa à Release `build-<commit>`. Na Central, cada commit vira uma versão; Instalar/Atualizar baixa o
pacote daquele commit (com o token, que fica na Central) e roda `instalar.sh` / `atualizar.sh` de dentro dele.
O `nq-project.json` diz isso à Central (botão **Identificar** no cadastro do projeto): pacote da Release,
arquivo `*linux-amd64.tar.gz`, scripts `instalar.sh`, `atualizar.sh`, `desinstalar.sh`, pasta `/opt/quasarlogs`,
porta 7070. Sem terminal os scripts não perguntam nada: a porta vem do cadastro do servidor (`NQ_PORT`) e o
`desinstalar.sh` faz a remoção simples (mantém banco, logs e configurações).

## O que se configura pela interface

| Tela | O que muda |
|---|---|
| Configurações > Geral | nome do sistema, **URL pública/domínio** (monta a URL do webhook), fuso horário, alerta de silêncio |
| Configurações > Coleta | portas UDP/TCP do syslog (reconfigura e reinicia o rsyslog na hora, validando antes), whitelist liga/desliga |
| Configurações > Retenção | dias de retenção (padrão 90), limite de uso do disco, limpeza manual, tamanho de cada dia |
| Configurações > Integração NetQuasar | **URL do webhook**, segredo HMAC (mostrar/gerar novo), origens permitidas, histórico de recebimentos; URL do NetQuasar + **puxar a lista** (1×/dia por padrão, botão «Importar agora») |
| Configurações > Rede | **IP/máscara, gateway, DNS** do contêiner e **porta da interface web**, ambos com desfazer automático em 2 min se não confirmar |
| Configurações > Usuários | administradores e operadores |
| Configurações > Sistema | estado dos serviços, ingestão, reiniciar rsyslog, auditoria, **atualizações** (verifica as versões publicadas e atualiza com um clique) |
| NAT (CGNAT) | busca **IP público + porta + horário → IP privado** (ou por IP privado), exporta CSV; espaço/crescimento do NAT; modo (agrupar / cada linha / ignorar), janela, retenção e limite de espaço do NAT |

### NAT (CGNAT) agrupado

O Hillstone manda duas linhas por conexão (`NAT444:sessionbasedA [...]` e `Traffic@FLOW: NAT: ... snat to ...`),
uns 2 mil logs/s. Com o modo **Agrupar** (padrão) essas linhas não vão para a tabela de logs: as duas viram o mesmo
evento e, a cada janela (padrão 5 min), o Quasar Logs grava **uma linha por (IP privado, IP público)** na tabela
`nat_sessions`, com a lista das portas públicas usadas, a primeira e a última conexão e quantos logs ela junta.
A busca por IP público + porta + horário continua exata (a porta precisa estar na lista e o horário dentro do
intervalo). Logs de bloco de portas (`NAT444:userbased`), Event e Threat continuam na tabela de logs como antes.

- Tabela particionada por dia (UTC); retenção própria (0 = a mesma dos logs).
- Limite de espaço (0 = 20% do disco): passando dele, apaga os dias mais antigos do NAT (nunca hoje nem ontem); se só
  hoje e ontem já passam, ou se o disco ficar com menos de 3% livre, **pausa** só a gravação do NAT e retoma sozinho.
- O limite de uso do disco (Retenção) também considera os dias do NAT.

> **Rede no LXC:** o Proxmox reescreve `/etc/network/interfaces` ao reiniciar o contêiner. Ao aplicar a rede pela
> interface, o Quasar Logs cria `/etc/network/.pve-ignore.interfaces` para o Proxmox não desfazer a mudança. A tela
> do Proxmox continua mostrando o IP antigo; se o *IP filter* do firewall do Proxmox estiver ligado, libere o novo.

> **Porta da interface web:** em *Configurações > Rede > Porta da interface web*. O serviço reinicia na porta nova
> (a coleta pelo rsyslog não para) e o navegador abre `http://IP:PORTA_NOVA/confirmar-porta`, que confirma sozinho.
> Se esse endereço não abrir (firewall, proxy), a porta anterior volta sozinha em 2 minutos. Não aceita 514, 10514
> nem 5432 (usadas pelo sistema) nem porta já ocupada. Libere a porta nova no firewall antes; se houver proxy
> reverso (HTTPS) na frente, ajuste o proxy também. Pela linha de comando: `QL_HTTP_ADDR=:PORTA` em
> `/etc/quasarlogs/quasarlogs.env` e `systemctl restart quasarlogs`.

## Licença (Central NQ)

O Quasar Logs só funciona com a licença liberada na Central NQ, como o NetQuasar. A Central entrega a chave do
servidor na instalação e na atualização (`NQ_LICENSE_KEY`, `NQ_CENTRAL_URL`, `NQ_PUBLIC_KEY`); os scripts gravam em
`/etc/quasarlogs/quasarlogs.env` (`QL_LICENSE_KEY`, `QL_CENTRAL_URL`, `QL_CENTRAL_PUBKEY`). A cada 5 min o Quasar Logs
faz o check-in assinado (`POST /agent/v1/check` com `"project":"QuasarLogs"`); a resposta vem assinada em Ed25519.

- Bloqueado na Central (cliente ou servidor), chave usada em outra máquina, sem contato há mais de 72 h ou sem chave:
  a interface mostra **Acesso bloqueado** e a API responde `403 license_blocked`. A **coleta continua** gravando os logs.
- *Configurações > Sistema > Licença*: situação, cliente, último contato, validade sem contato e *Verificar agora*.
- O projeto precisa estar cadastrado no servidor na Central (tela Projetos), com o nome «QuasarLogs» ou «Quasar Logs».
- Instalação manual, fora da Central: `NQ_LICENSE_KEY=… NQ_CENTRAL_URL=https://central… NQ_PUBLIC_KEY=… bash instalar.sh`
  (a chave pública está em `https://central…/agent/v1/pubkey`).
- Pacote de desenvolvimento (`go run`, sem `-X …/license.Enforce=true`) e sem chave: licença desligada.

Contrato completo: `Central-NetQuasar/docs/padrao-projetos/01-contrato-central.md` §12.

## Verificar, atualizar e remover

```bash
bash /opt/quasarlogs/verificar.sh                                       # saúde completa (só lê, não altera nada)
bash /opt/quasarlogs/verificar.sh --rapido                              # sem o envio do syslog de teste
bash /opt/quasarlogs/atualizar.sh quasarlogs-0.2.0-linux-amd64.tar.gz   # ou uma URL do pacote
bash /opt/quasarlogs/atualizar.sh --reverter                            # volta manualmente para a versão anterior
bash /opt/quasarlogs/desinstalar.sh                                     # pergunta: simples ou completa
```

**Pela interface:** *Configurações > Sistema > Atualizações* lista as versões publicadas no GitHub (Releases
`build-<commit>` que o GitHub Actions gera a cada push na main, e tags `v*`) mais novas que a instalada, e o menu
mostra «Atualização disponível» para os administradores. Procura sozinho a cada 12 horas (ou no botão «Verificar
agora»). «Atualizar» roda o mesmo `atualizar.sh` numa unidade própria do systemd (`quasarlogs-update`), com as
cópias de segurança, verificações e volta automática; a tela acompanha o registro até o fim. Só aceita pacotes do
repositório configurado (`QL_UPDATE_REPO`, padrão `Kallebe-Assis/QuasarLogs`). Precisa de acesso a
`api.github.com` e `github.com`.

Todos os scripts conferem cada etapa e mostram **✔ ok, ! aviso, ✘ erro**, com um resumo no fim e o registro
completo em `/var/log/quasarlogs/`. Saem com código 0 só se não houver erro, então o `verificar.sh` serve para
monitoramento (cron, Zabbix).

- **instalar.sh**: antes de mexer em qualquer coisa confere sistema, memória, disco, internet/DNS, apt e portas
  livres; depois confere cada arquivo copiado (sha256), o banco, o rsyslog, o serviço e envia um syslog de teste
  que precisa chegar ao banco. Pode rodar de novo sem perder nada.
- **atualizar.sh**: confere o pacote novo e a saúde atual, salva as configurações do banco (sem os logs) e os
  arquivos da versão atual em `/var/lib/quasarlogs/backups`, troca e verifica tudo. Volta sozinho para a versão
  anterior se o serviço não subir, cair em reinícios seguidos, ou se a coleta parar de funcionar. Se a conexão
  SSH cair no meio, a atualização continua até o fim; se for interrompida com Ctrl+C durante a troca, reverte.
- **desinstalar.sh**: lista o que está instalado, faz cópia das configurações em `/root` antes da remoção
  completa e no fim confere que cada item saiu (e que rsyslog e PostgreSQL continuam funcionando).
- **verificar.sh**: arquivos e permissões, PostgreSQL, rsyslog (portas, fila em disco), serviço, API, teste ponta a
  ponta, disco, memória, CPU, swap, NTP e falta de memória nas últimas 24 h.

## Linha de comando (só se precisar)

```bash
quasarlogs version
quasarlogs reset-password admin        # gera senha nova (recuperar acesso)
systemctl status quasarlogs rsyslog
journalctl -u quasarlogs -f
```

Arquivos: `/opt/quasarlogs` (programa), `/etc/quasarlogs/quasarlogs.env` (banco e portas internas),
`/var/lib/quasarlogs` (dados do serviço), `/etc/rsyslog.d/10-quasarlogs.conf` (gerado).

## Desenvolvimento

Requisitos: Go 1.24+, Node 20+, PostgreSQL (ou Docker).

```bash
# banco de teste
docker run -d --name ql-pg -e POSTGRES_USER=quasarlogs -e POSTGRES_PASSWORD=quasarlogs -p 5432:5432 postgres:15

# API (lê .env do diretório atual)
echo "QL_HTTP_ADDR=:8080" > .env && echo "QL_DATA_DIR=./data" >> .env
go run ./cmd/quasarlogs

# interface com recarga automática (proxy de /api para :8080)
cd web && npm install && npm run dev
```

Pacote de instalação: `bash scripts/build-release.sh` → `release/quasarlogs-<versão>-linux-amd64.tar.gz`
(binário com a interface embutida; o servidor do cliente não precisa de Go, Node nem do código).

Integração com o NetQuasar: no NetQuasar, *Integrações → Webhook de equipamentos* com a URL e o segredo de
*Configurações > Integração NetQuasar* (o Quasar Logs entende o formato nativo do NetQuasar). Detalhes, tabela de
campos/tipos e o formato próprio em [docs/WEBHOOK-NETQUASAR.md](docs/WEBHOOK-NETQUASAR.md).

## Ainda não feito

- HTTPS próprio (por enquanto use um proxy reverso na frente e `QL_TRUST_PROXY=true`).
