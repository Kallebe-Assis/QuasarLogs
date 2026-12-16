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
NetQuasar ──webhook assinado (HMAC)──▶ quasarlogs: cadastra/atualiza equipamentos ativos = whitelist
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
| Configurações > Integração NetQuasar | **URL do webhook**, segredo HMAC (mostrar/gerar novo), origens permitidas, histórico de recebimentos |
| Configurações > Rede | **IP/máscara, gateway, DNS** do contêiner, com desfazer automático em 2 min se não confirmar |
| Configurações > Usuários | administradores e operadores |
| Configurações > Sistema | estado dos serviços, ingestão, reiniciar rsyslog, auditoria |

> **Rede no LXC:** o Proxmox reescreve `/etc/network/interfaces` ao reiniciar o contêiner. Ao aplicar a rede pela
> interface, o Quasar Logs cria `/etc/network/.pve-ignore.interfaces` para o Proxmox não desfazer a mudança. A tela
> do Proxmox continua mostrando o IP antigo; se o *IP filter* do firewall do Proxmox estiver ligado, libere o novo.

## Verificar, atualizar e remover

```bash
bash /opt/quasarlogs/verificar.sh                                       # saúde completa (só lê, não altera nada)
bash /opt/quasarlogs/verificar.sh --rapido                              # sem o envio do syslog de teste
bash /opt/quasarlogs/atualizar.sh quasarlogs-0.2.0-linux-amd64.tar.gz   # ou uma URL do pacote
bash /opt/quasarlogs/atualizar.sh --reverter                            # volta manualmente para a versão anterior
bash /opt/quasarlogs/desinstalar.sh                                     # pergunta: simples ou completa
```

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

Integração com o NetQuasar: contrato do webhook em [docs/WEBHOOK-NETQUASAR.md](docs/WEBHOOK-NETQUASAR.md).

## Ainda não feito

- Licenciamento pela Central NQ (decidido para uma fase posterior).
- Lado do NetQuasar (tela de domínios/webhook e disparo ao salvar equipamento ativo).
- HTTPS próprio (por enquanto use um proxy reverso na frente e `QL_TRUST_PROXY=true`).
