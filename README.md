# Quasar Logs

**Quasar Logs** é o coletor de logs **Syslog** do provedor: recebe, guarda e deixa pesquisar tudo o que os
equipamentos de rede mandam (OLTs, MikroTik, roteadores, switches gerenciáveis, firewalls/CGNAT) e responde, com
exatidão, **quem usava um IP público e uma porta num horário** (CGNAT, ofícios do Marco Civil).

Faz parte da família Quasar (NetQuasar, Central NQ): recebe o cadastro de equipamentos do **NetQuasar** e é
licenciado pela **Central NQ**. Foi feito para rodar num contêiner **LXC Debian 12** pequeno (1 vCPU, 2 GB de RAM,
50 GB de disco) e para ser configurado **pela interface web**, quase sem linha de comando.

---

## Sumário

1. [O que ele faz](#o-que-ele-faz)
2. [Como funciona](#como-funciona)
3. [Telas](#telas)
4. [Instalar](#instalar)
5. [O que se configura pela interface](#o-que-se-configura-pela-interface)
6. [NAT (CGNAT)](#nat-cgnat)
7. [Segurança](#segurança)
8. [Verificar, atualizar e remover](#verificar-atualizar-e-remover)
9. [Licença (Central NQ)](#licença-central-nq)
10. [Arquivos, variáveis e banco](#arquivos-variáveis-e-banco)
11. [Linha de comando](#linha-de-comando)
12. [Desenvolvimento](#desenvolvimento)
13. [Limites conhecidos](#limites-conhecidos)

---

## O que ele faz

- **Coleta syslog** por UDP e TCP (porta 514 por padrão, configurável), aguentando picos de milhares de mensagens
  por segundo sem perder nada: se o serviço ou o banco pararem, o rsyslog segura os logs numa fila em disco.
- **Whitelist de origens**: só grava logs de equipamentos **autorizados**. O que chega de IPs desconhecidos aparece
  em *Equipamentos > Desconhecidos* (com a última mensagem), para aprovar com um clique ou ignorar.
- **Pesquisa rápida** nos logs: texto livre com aspas e exclusão; filtros detalhados (período; equipamentos — só estes
  ou todos menos estes —; tipo; IP/rede de origem; severidades; facility; «contém todas / alguma / nenhuma destas
  palavras»; programa e hostname com «contém / não contém»); paginação com total; modo **ao vivo**; exportação
  CSV/TXT (até 2 milhões de linhas).
- **CGNAT**: junta os logs de NAT por conexão (Hillstone NAT444 e Traffic NAT) em linhas por cliente, ocupando uma
  fração do espaço, e mostra **equipamento → IP privado → IP público** de saída. A busca por IP público + porta +
  horário continua exata. Exporta CSV para anexar à resposta de ofício.
- **Dashboard**: equipamentos enviando agora, silenciosos (pararam de mandar), logs em 24 h, erros, volume por hora, dia ou mês,
  severidades, uso de disco.
- **Retenção por dias** e **proteção de disco**: apaga dias inteiros antigos (rápido, sem inchar o banco) e, se o
  disco passar do limite, apaga os mais antigos antes do prazo.
- **Integração com o NetQuasar**: o cadastro de equipamentos vem por webhook assinado (HMAC) e, como garantia, por
  importação periódica da lista.
- **Tudo pela interface**: portas do syslog, retenção, integração, **IP/gateway/DNS do contêiner** e **porta da
  interface web** (estas duas com desfazer automático se você não confirmar), usuários e atualização com um clique.
- **Auditoria** de tudo o que muda (e das consultas de NAT), guardada por 1 ano.
- **Scripts que conferem cada passo**: instalar, atualizar (com volta automática), desinstalar e verificar a saúde.

## Como funciona

```
equipamentos ──syslog UDP/TCP 514──▶ rsyslog ──JSON por TCP local (127.0.0.1:10514)──▶ quasarlogs ──COPY──▶ PostgreSQL
                                     (fila em memória + disco:        (whitelist em memória,   (logs particionados
                                      se o quasarlogs parar,           lotes de 2000,           por dia; NAT
                                      nada se perde)                   agrupador de NAT)        agrupado à parte)

NetQuasar  ──webhook de equipamentos (HMAC)──▶ quasarlogs   cadastra/atualiza equipamentos (+ IPs extras) = whitelist
quasarlogs ──puxa export.json (1×/dia)──────▶ NetQuasar     garantia se algum envio se perder
quasarlogs ──check-in assinado a cada 5 min──▶ Central NQ   licença
navegador  ──HTTP :7070─────────────────────▶ quasarlogs   interface React embutida + API /api/v1
```

### Componentes

| Peça | Papel |
|---|---|
| **rsyslog** (do Debian) | Recebe UDP (buffer de 4 MB) e TCP, converte cada mensagem em JSON e entrega ao Quasar Logs por TCP local. Fila de 200 mil mensagens em memória e até 2 GB em disco (`quasarlogs_fila`), salva no desligamento. Os logs do próprio contêiner continuam indo para `/var/log` (o Quasar Logs usa um *ruleset* próprio). O arquivo `/etc/rsyslog.d/10-quasarlogs.conf` é **gerado pelo Quasar Logs** a partir de *Configurações > Coleta*; se uma versão nova mudar o formato, o serviço o reaplica sozinho ao subir. |
| **quasarlogs** (binário Go único) | Recebe o JSON do rsyslog, aplica a whitelist (em memória, recarregada a cada mudança e a cada minuto), grava em lotes de até 2000 com `COPY`, conta logs por hora para o painel, agrupa o NAT, faz a manutenção (partições, retenção, disco), atende a API e serve a interface (React embutido no binário). A ingestão e a manutenção usam conexões próprias com o banco, para uma consulta pesada na tela não atrasar a gravação. |
| **PostgreSQL** (do Debian) | Logs em tabela **particionada por dia** (UTC): apagar um dia é um `DROP` instantâneo. Ajustado para 1 vCPU / 2 GB (`shared_buffers=256MB`, `synchronous_commit=off`). |
| **ql-helper** (`/opt/quasarlogs/bin/ql-helper`) | O serviço roda como o usuário `quasarlogs`, sem privilégios. O que precisa de root (aplicar o rsyslog, trocar rede/porta, iniciar atualização) passa por este script, chamado via `sudo` com uma lista fechada de comandos e conferência de tudo o que recebe (veja [Segurança](#segurança)). |

### Caminho de um log

1. O equipamento manda o syslog para o IP do contêiner.
2. O rsyslog recebe, monta o JSON (IP de origem, hostname, horários, facility, severidade, programa, mensagem) e
   entrega ao Quasar Logs. Se o Quasar Logs estiver parado ou lento, a mensagem espera na fila do rsyslog.
3. O Quasar Logs confere o IP de origem na whitelist (IP principal do equipamento ou um dos IPs extras):
   - **autorizado**: vai para o lote, gravado com `COPY` quando chega a 2000 mensagens ou logo em seguida;
   - **desconhecido**: é descartado e só contado em *Desconhecidos* (com a última mensagem);
   - **NAT por conexão** de um equipamento autorizado: vai para o agrupador de NAT (veja [NAT](#nat-cgnat)).
4. Se o banco cair, o lote espera e é tentado de novo; no desligamento, o que não deu para gravar vai para um arquivo
   em `/var/lib/quasarlogs` e é gravado quando o serviço voltar.
5. Um horário absurdo do equipamento (mais de 1 min no futuro ou mais de 7 dias no passado) é trocado pelo horário de
   chegada.

### Manutenção automática (a cada 10 minutos)

- Cria as partições dos próximos dias (os logs nunca caem na partição padrão se o relógio estiver certo).
- **Retenção**: apaga os dias além do prazo (padrão 90 dias; o NAT pode ter prazo próprio).
- **Proteção de disco**: passando do limite (padrão 90% do disco), apaga os dias mais antigos antes do prazo, nunca
  hoje nem ontem.
- Limpa sessões vencidas, desconhecidos sem notícia há 30 dias, recebimentos do webhook com mais de 30 dias e
  auditoria com mais de 1 ano.

## Telas

| Tela | O que tem |
|---|---|
| **Dashboard** | Equipamentos enviando agora / silenciosos / que nunca enviaram, logs e erros em 24 h, gráfico de volume **por hora (24 h), dia (30 dias) ou mês (12 meses)** no fuso configurado, severidades e disco. Atualiza a cada 15 s. |
| **Logs** | Pesquisa (atalho `/`), período, botão **Filtros**, que abre o modal de filtros detalhados (tipo de equipamento e facility em menus de múltipla escolha; datas com hora em 24 h), etiquetas removíveis com os filtros aplicados, contagem «na página / total», paginação (início, anterior, atualizar, próxima, fim) com 50/100/200/500 por página, **ao vivo** (busca o que chegou a cada 3 s) e exportação CSV/TXT da mesma janela da tela. Clicar num log abre os detalhes, com atalhos («só este equipamento», «só este programa», «só esta severidade», copiar). |
| **NAT (CGNAT)** | Ao abrir, mostra o que saiu nos últimos 15 minutos. Filtros: equipamento, IP privado (ou rede), IP público, porta pública, data/hora e margem. Resultado: **equipamento, IP privado → IP público** e período; clicando numa linha, abrem os intervalos com as portas e os protocolos. CSV detalhado. Abaixo: armazenamento e configuração do NAT. |
| **Equipamentos** | Autorizados (cadastro manual ou vindo do NetQuasar, IPs extras, tipo, último log, silenciosos) e **Desconhecidos** (aprovar / ignorar). |
| **Configurações** (só administradores) | Geral, Coleta (Syslog), Retenção, Integração NetQuasar, **Como configurar o equipamento** (comandos de exemplo com o IP e a porta certos), Rede, Usuários, **Backup** (cópia na Central, baixar e importar) e Sistema (serviços, ingestão, licença, **atualizações**, auditoria). |

Todo botão **Atualizar** (o do topo das telas, o dos cards de Serviços, Licença, Atualizações e Recebimentos) mostra
um spinner no meio da tela com o fundo borrado por pelo menos 2 segundos e, no fim, um aviso no canto dizendo se deu
certo ou o que falhou.

Perfis: **Administrador** (tudo) e **Operador** (consulta logs, NAT e equipamentos). Ninguém pode mudar o próprio
perfil nem se desativar, e sempre sobra pelo menos um administrador ativo.

## Instalar

### Requisitos

- Debian 12 (contêiner LXC ou VM), x86_64, systemd. Recomendado: 1 vCPU, 2 GB de RAM, 50 GB de disco e IP fixo.
- Pacotes do Debian: rsyslog, postgresql, sudo, curl, openssl, iproute2 e ifupdown (o instalador instala o que
  faltar).
- **Sem internet também funciona**: se os pacotes já estiverem instalados, o instalador nem tenta usar o apt. Se
  faltar algum, ele diz exatamente quais instalar (por um espelho/proxy do apt ou com os `.deb` copiados).

### Passos (no contêiner, como root)

```bash
tar -xzf quasarlogs-0.2.9-linux-amd64.tar.gz
cd quasarlogs-0.2.9-linux-amd64
bash instalar.sh                 # interface na porta 7070  (ou: bash instalar.sh --porta 8080)
```

1. Abra `http://IP-DO-CONTÊINER:7070` e crie o administrador (primeiro acesso).
2. Aponte o syslog dos equipamentos para o IP do contêiner, porta 514 (exemplos prontos em *Configurações > Como
   configurar o equipamento*).
3. Autorize os equipamentos em *Equipamentos* (ou aprove os que aparecerem em *Desconhecidos*, ou deixe o NetQuasar
   sincronizar).

O instalador pode rodar de novo a qualquer momento: mantém o banco, a senha do banco, a porta (inclusive a trocada
pela interface), a licença e as demais linhas `QL_` do arquivo de configuração.

> **IP privado ou válido?** O Quasar Logs não precisa de IP válido: os equipamentos só precisam alcançá-lo. Prefira
> uma rede de gerência privada e não exponha a interface na internet sem um proxy com HTTPS.

### Pela Central NQ (tela Projetos)

A cada push na `main`, o GitHub Actions (`.github/workflows/pacote.yml`) gera o pacote e o anexa à Release
`build-<commit>` (as tags `v*` viram releases normais; ficam as 10 builds mais recentes). **Cada commit é uma versão
nova**: o arquivo `VERSION` guarda só `MAIOR.MENOR` (ex.: `0.2`) e o último número é a quantidade de commits
(`0.2.9`, `0.2.10`, ...), então a lista de atualizações sempre mostra números crescentes. Na Central, cada commit é
uma versão: Instalar/Atualizar baixa o pacote daquele commit e roda `instalar.sh` / `atualizar.sh` de dentro dele.
O `nq-project.json` descreve isso à Central (pacote `*linux-amd64.tar.gz`, scripts, pasta `/opt/quasarlogs`, porta
7070). Pela Central os scripts não perguntam nada: a porta da primeira instalação vem do cadastro do servidor
(`NQ_PORT`) e o `desinstalar.sh` faz a remoção simples.

## O que se configura pela interface

| Tela | O que muda |
|---|---|
| Configurações > Geral | Nome do sistema, **URL pública/domínio** (monta a URL do webhook), fuso horário e horas sem log para considerar um equipamento silencioso. |
| Configurações > Coleta | Portas UDP/TCP do syslog e liga/desliga de cada uma (valida, reconfigura e reinicia o rsyslog na hora) e whitelist liga/desliga. |
| Configurações > Retenção | Dias de retenção (padrão 90), limite de uso do disco, limpeza manual e tamanho de cada dia. |
| Configurações > Integração NetQuasar | URL do webhook e segredo HMAC (mostrar/gerar novo), origens permitidas, desativar quem não veio na sincronização completa e histórico de recebimentos; URL do NetQuasar para **puxar a lista** (1×/dia por padrão, botão «Importar agora»). Detalhes em [docs/WEBHOOK-NETQUASAR.md](docs/WEBHOOK-NETQUASAR.md). |
| Configurações > Rede | **IP/máscara, gateway e DNS** do contêiner e **porta da interface web**, os dois com confirmação pelo endereço novo e desfazer automático em 2 minutos. |
| Configurações > Usuários | Administradores e operadores, redefinição de senha. |
| Configurações > Backup | **Cópia na Central NQ** (último envio, *Enviar agora*), **baixar** a configuração (.json) e **importar** (restaurar; nada é apagado, usuários só se marcar). |
| Configurações > Sistema | Estado dos serviços e da ingestão, reiniciar o rsyslog, licença, **atualizações** e auditoria (com filtros por tipo de ação, inclusive consultas de NAT). |
| NAT (CGNAT) | Modo (agrupar / cada linha / ignorar), janela do agrupamento, retenção e limite de espaço do NAT. |

### Trocar a rede ou a porta com segurança

- **Rede** (*Configurações > Rede*): o Quasar Logs agenda o desfazer **antes** de mexer, aplica e pede que você abra
  `http://IP_NOVO:PORTA/confirmar-rede`. Sem confirmação em 2 minutos, a rede anterior volta sozinha. No LXC, cria
  `/etc/network/.pve-ignore.interfaces` para o Proxmox não desfazer a mudança ao reiniciar o contêiner (a tela do
  Proxmox continua mostrando o IP antigo; se o *IP filter* do firewall do Proxmox estiver ligado, libere o novo).
- **Porta da interface web**: o serviço reinicia na porta nova (a coleta não para) e o navegador abre
  `http://IP:PORTA_NOVA/confirmar-porta`, que confirma sozinho. Sem confirmação, a porta anterior volta em 2 minutos.
  Não aceita 514, 10514, 5432 nem porta ocupada. Libere a porta nova no firewall antes (e no proxy, se houver).
- Se o contêiner **reiniciar** antes da confirmação, a unidade `quasarlogs-boot-check` desfaz a troca no boot.
- Pela linha de comando: `QL_HTTP_ADDR=:PORTA` em `/etc/quasarlogs/quasarlogs.env` e `systemctl restart quasarlogs`.

## NAT (CGNAT)

O Hillstone manda duas linhas por conexão (`NAT444:sessionbasedA [...]` e `Traffic@FLOW: NAT: ... snat to ...`),
uns 2 mil logs/s. Guardar cada linha lotaria o disco em dias. Com o modo **Agrupar** (padrão):

1. As duas linhas viram o mesmo evento (a repetida é descartada).
2. Durante a janela (padrão 5 min), os eventos de cada **(equipamento, IP privado, IP público)** são somados em
   memória: primeira e última conexão, portas públicas usadas, protocolos e quantos logs entraram.
3. No fim da janela, tudo vira **uma linha** em `nat_sessions` (particionada por dia). Uma linha costuma juntar
   centenas de logs.
4. A busca por **IP público + porta + horário** é exata: a linha só aparece se a porta está na lista dela e o horário
   está entre a primeira e a última conexão.

A tela mostra um resumo por **equipamento → IP privado → IP público** e, ao abrir uma linha, os intervalos com as
portas. Logs de bloco de portas (`NAT444:userbased`), Event e Threat não passam pelo agrupador: ficam na tabela de
logs.

- **Retenção própria** (0 = a mesma dos logs). O Marco Civil (art. 13) pede 1 ano dos registros de conexão.
- **Limite de espaço** (0 = 20% do disco): passando dele, apaga os dias mais antigos do NAT (nunca hoje nem ontem).
  Se só hoje e ontem já passam do limite, ou se o disco ficar com menos de 3% livre, **pausa** só a gravação do NAT e
  retoma sozinho. O limite de disco da Retenção também considera o NAT.
- Com o banco fora, os grupos esperam em memória (até 300 mil, ~75 MB) e, no desligamento, vão para um arquivo.
- Sem IP nem porta, a busca aceita no máximo 24 horas de período (para não varrer meses de NAT).

## Segurança

- **Serviço sem privilégios**: roda como `quasarlogs`. Só o `ql-helper` roda como root, via `sudo`, e o sudo só
  permite esse arquivo.
- **O helper não confia no que o serviço escreve**: os arquivos de preparação são copiados sem seguir links e
  conferidos linha a linha. O do rsyslog só pode ter as entradas imudp/imtcp e a saída omfwd para o próprio servidor;
  o da rede, só endereço, máscara, gateway, DNS e o que já existia; o resolv.conf, só nameserver/search/domain/options.
  Cópias de segurança, desfazer de rede/porta e andamento da atualização ficam em `/var/lib/quasarlogs-root`, que só
  o root altera. A atualização só aceita pacotes do repositório configurado.
- **Interface**: sessão por cookie `HttpOnly` (12 h); senhas com bcrypt; bloqueio após 10 tentativas erradas por IP
  em 15 min; mesmo tempo de resposta para usuário inexistente; cabeçalho anti-CSRF (`X-QL-Request`) em toda
  alteração; cabeçalhos de segurança; cache desligado na API; no máximo 2 exportações ao mesmo tempo.
- **Webhook do NetQuasar**: assinatura HMAC-SHA256, janela de ±5 min, proteção contra repetição e lista opcional de
  IPs de origem. Uma sincronização vazia nunca desativa todos os equipamentos, e uma sincronização em lotes só
  desativa quem não veio quando **todos** os lotes chegaram.
- **Banco**: senha aleatória gravada só em `/etc/quasarlogs/quasarlogs.env` (`root:quasarlogs` 0640). O instalador
  não a escreve em registro nem na linha de comando.
- Sem HTTPS próprio: use um proxy reverso (nginx, Caddy, Traefik) na frente e `QL_TRUST_PROXY=true`.

## Verificar, atualizar e remover

```bash
bash /opt/quasarlogs/verificar.sh                                       # saúde completa (só lê; código 0 = sem erro)
bash /opt/quasarlogs/verificar.sh --rapido                              # sem o envio do syslog de teste
bash /opt/quasarlogs/atualizar.sh quasarlogs-0.2.9-linux-amd64.tar.gz   # ou uma URL do pacote
bash /opt/quasarlogs/atualizar.sh --reverter                            # volta manualmente para a versão anterior
bash /opt/quasarlogs/desinstalar.sh                                     # pergunta: simples ou completa
```

**Pela interface:** *Configurações > Sistema > Atualizações* lista as versões publicadas no GitHub mais novas que a
instalada, e o menu mostra «Atualização disponível» aos administradores. Procura sozinho a cada 12 horas (ou no botão
«Verificar agora»). «Atualizar» roda o mesmo `atualizar.sh` numa unidade própria do systemd (`quasarlogs-update`),
com cópias de segurança, verificações e volta automática. A tela acompanha o registro até o fim, mesmo enquanto o
serviço reinicia ou se você recarregar a página (o estado vem do próprio systemd); enquanto roda, os botões de
atualizar somem; no fim aparece o resultado (concluída ou não concluída, com o registro) e um aviso no canto. Só aceita pacotes do
repositório configurado (`QL_UPDATE_REPO`, padrão `Kallebe-Assis/QuasarLogs`) e precisa de acesso a
`api.github.com` e `github.com`. Sem internet, atualize copiando o pacote e rodando o `atualizar.sh`.

Todos os scripts conferem cada etapa e mostram **✔ ok, ! aviso, ✘ erro**, com resumo no fim e registro completo em
`/var/log/quasarlogs/`.

- **instalar.sh**: confere sistema, memória, disco, portas e o pacote (sha256 de cada arquivo); instala só os pacotes
  que faltam; prepara o banco, o rsyslog, o serviço e o desfazer no boot; envia um syslog de teste que precisa chegar
  ao banco.
- **atualizar.sh**: confere o pacote novo e a saúde atual; salva as configurações do banco (sem os logs), os arquivos
  da versão atual e o ajuste do PostgreSQL em `/var/lib/quasarlogs-root/backups`; troca e verifica tudo. **Volta
  sozinho** se o serviço não subir, cair em reinícios seguidos ou se a coleta parar. Queda do SSH não interrompe;
  Ctrl+C durante a troca reverte. Guarda as 10 últimas cópias do banco e as 3 últimas dos arquivos.
- **desinstalar.sh**: *simples* (remove o programa e mantém banco, dados, configurações e a fila do rsyslog) ou
  *completa* (apaga tudo, com uma cópia das configurações em `/root` antes). Desfaz uma troca de rede ainda não
  confirmada e, no fim, confere que cada item saiu e que o rsyslog e o PostgreSQL continuam funcionando.
- **verificar.sh**: arquivos e permissões, PostgreSQL, rsyslog (portas, fila em disco), serviço, API, teste ponta a
  ponta (a mensagem de teste é apagada depois), partição de amanhã, trocas de rede/porta pendentes, disco, memória,
  CPU, swap, NTP e falta de memória nas últimas 24 h. Serve para monitoramento (cron, Zabbix).

## Licença (Central NQ)

O Quasar Logs só funciona com a licença liberada na Central NQ, como o NetQuasar. A Central entrega a chave do
servidor na instalação e na atualização (`NQ_LICENSE_KEY`, `NQ_CENTRAL_URL`, `NQ_PUBLIC_KEY`); os scripts gravam em
`/etc/quasarlogs/quasarlogs.env` (`QL_LICENSE_KEY`, `QL_CENTRAL_URL`, `QL_CENTRAL_PUBKEY`). A cada 5 min o Quasar Logs
faz o check-in assinado (`POST /agent/v1/check` com `"project":"QuasarLogs"`); a resposta vem assinada em Ed25519.

- Bloqueado na Central (cliente ou servidor), chave usada em outra máquina, sem contato há mais de 72 h ou sem chave:
  a interface mostra **Acesso bloqueado** e a API responde `403 license_blocked`. A **coleta continua** gravando os
  logs.
- *Configurações > Sistema > Licença*: situação, cliente, último contato, validade sem contato e *Verificar agora*.
- O projeto precisa estar cadastrado no servidor na Central (tela Projetos), com o nome «QuasarLogs» ou «Quasar Logs».
- Instalação manual, fora da Central: `NQ_LICENSE_KEY=… NQ_CENTRAL_URL=https://central… NQ_PUBLIC_KEY=… bash instalar.sh`
  (a chave pública está em `https://central…/agent/v1/pubkey`).
- Binário de desenvolvimento (`go run`, sem `-X …/license.Enforce=true`) e sem chave: licença desligada.

Contrato completo: `Central-NetQuasar/docs/padrao-projetos/01-contrato-central.md` §12.

### Backup de configuração na Central

Com a licença configurada, o Quasar Logs envia para a Central um arquivo **só com a configuração** (tabela `settings`,
equipamentos, IPs extras e usuários com o hash da senha; nada de logs nem NAT): sozinho a cada 24 h (o primeiro ~3 min
depois de subir) e sempre que a Central pede (backup agendado dela ou *Fazer backup agora* na aba **Backups** do
servidor). O arquivo vai cifrado com a chave de licença (`POST /agent/v1/config-backup` com `"project":"QuasarLogs"`) e
o estado do último envio segue no check-in (`config_backup`), que é o que coloca o Quasar Logs no backup agendado.
Estado local em `/var/lib/quasarlogs/central-config-backup.json`.

Restaurar: baixe o backup na Central (aba Backups do servidor) e importe em *Configurações > Backup > Importar
configuração*. Formato: `_schema.kind = "quasarlogs_configuration"`, versão 1. Código: `internal/cfgbackup`.

## Arquivos, variáveis e banco

### Pastas e arquivos

| Caminho | O que é |
|---|---|
| `/opt/quasarlogs/` | Programa: `bin/quasarlogs`, `bin/ql-helper`, scripts de manutenção e `VERSION`. |
| `/etc/quasarlogs/quasarlogs.env` | Configuração de inicialização (banco, portas internas, licença). `root:quasarlogs` 0640. |
| `/var/lib/quasarlogs/` | Dados do serviço: `staging/` (arquivos para o helper), estado da licença e pendências em disco. |
| `/var/lib/quasarlogs-root/` | Só do root: `backups/` (cópias das atualizações), desfazer de rede/porta e andamento da atualização. |
| `/var/log/quasarlogs/` | Registros dos scripts (instalar, atualizar, verificar). |
| `/etc/rsyslog.d/10-quasarlogs.conf` | Gerado pelo Quasar Logs (não edite à mão). |
| `/etc/postgresql/<versão>/main/conf.d/quasarlogs.conf` | Ajuste do PostgreSQL para 1 vCPU / 2 GB. |
| `/etc/systemd/system/quasarlogs.service`, `quasarlogs-boot-check.service` | Serviço e desfazer de rede/porta no boot. |
| `/etc/sudoers.d/quasarlogs` | Permite ao serviço chamar só o `ql-helper`. |

### Variáveis (`/etc/quasarlogs/quasarlogs.env`)

| Variável | Padrão | Para quê |
|---|---|---|
| `QL_DATABASE_URL` | gerada na instalação | Conexão com o PostgreSQL. |
| `QL_HTTP_ADDR` | `:7070` | Endereço/porta da interface web. |
| `QL_INGEST_ADDR` | `127.0.0.1:10514` | Onde o rsyslog entrega os logs. |
| `QL_DATA_DIR` | `/var/lib/quasarlogs` | Dados do serviço. |
| `QL_HELPER` | `/opt/quasarlogs/bin/ql-helper` | Helper de root (vazio = ações de sistema indisponíveis). |
| `QL_RSYSLOG_CONF` | `/etc/rsyslog.d/10-quasarlogs.conf` | Arquivo do rsyslog gerado. |
| `QL_DISK_PATH` | `/` | Disco medido pela proteção de disco. |
| `QL_TRUST_PROXY` | `false` | Aceitar `X-Forwarded-For`/`-Proto` de um proxy reverso. |
| `QL_UPDATE_REPO` | `Kallebe-Assis/QuasarLogs` | Repositório do GitHub das atualizações. |
| `QL_UPDATE_DIR` | `/var/lib/quasarlogs-root/update` | Onde o helper grava o andamento da atualização. |
| `QL_LICENSE_KEY`, `QL_CENTRAL_URL`, `QL_CENTRAL_PUBKEY` | — | Licença da Central NQ. |

### Tabelas principais

| Tabela | Conteúdo |
|---|---|
| `logs` | Os logs, particionados por dia (`logs_pAAAAMMDD`), mais `logs_default` para horários fora das partições. |
| `nat_sessions` | NAT agrupado, particionado por dia. |
| `devices`, `device_ips` | Equipamentos autorizados (whitelist) e IPs extras. |
| `unknown_sources` | IPs desconhecidos que mandaram logs. |
| `log_stats_hourly` | Contagem por hora, equipamento e severidade (painel). |
| `users`, `sessions` | Usuários e sessões. |
| `settings` | Tudo o que se configura pela interface. |
| `audit_events`, `webhook_deliveries` | Auditoria (1 ano) e recebimentos do webhook (30 dias). |

As migrações (`internal/db/migrations/*.sql`) rodam sozinhas ao subir o serviço e são sempre **aditivas**, para que
uma volta de versão funcione com o banco como está.

## Linha de comando

```bash
quasarlogs version
quasarlogs reset-password admin        # gera uma senha nova e reativa o usuário (recuperar acesso)
systemctl status quasarlogs rsyslog
journalctl -u quasarlogs -f
```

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

Testes: `go vet ./... && go test ./...` e `cd web && npx tsc --noEmit`. Pacote de instalação:
`bash scripts/build-release.sh` → `release/quasarlogs-<versão>-linux-amd64.tar.gz` (binário com a interface
embutida; o servidor não precisa de Go, Node nem do código).

### Estrutura do código

| Pasta | Conteúdo |
|---|---|
| `cmd/quasarlogs` | Ponto de entrada: sobe o banco, a ingestão, o NAT, a manutenção, a licença, as atualizações e a API. |
| `internal/ingest` | Recebe o JSON do rsyslog: whitelist, lotes `COPY`, desconhecidos e contagem por hora. |
| `internal/nat` | Reconhece as linhas de NAT e agrupa por janela. |
| `internal/maint` | Partições, retenção, proteção de disco e limpezas. |
| `internal/store` | Consultas SQL (logs, NAT, equipamentos, usuários, auditoria, sincronização com o NetQuasar). |
| `internal/api` | API HTTP (chi), autenticação, webhook, licença e entrega da interface. |
| `internal/system` | rsyslog, rede, porta e atualização (via helper). |
| `internal/update` | Procura versões no GitHub e lê o andamento da atualização. |
| `internal/license` | Check-in com a Central NQ. |
| `internal/settings`, `internal/config`, `internal/db` | Configurações da interface, variáveis de ambiente, conexão e migrações. |
| `web/` | Interface React + Vite (TypeScript); o build vai para `internal/web/dist` e entra no binário. |
| `deploy/` | Helper, sudoers, unidades do systemd e ajuste do PostgreSQL. |
| `scripts/` | instalar, atualizar, desinstalar, verificar, `lib.sh` e geração do pacote. |

Integração com o NetQuasar: no NetQuasar, *Integrações → Webhook de equipamentos*, com a URL e o segredo de
*Configurações > Integração NetQuasar*. Formatos e campos em [docs/WEBHOOK-NETQUASAR.md](docs/WEBHOOK-NETQUASAR.md).

## Limites conhecidos

- Ainda não tem HTTPS próprio: use um proxy reverso e `QL_TRUST_PROXY=true`.
- O agrupamento de NAT reconhece o formato do Hillstone; NAT de outros fabricantes fica como log comum.
- Pensado para um único servidor (sem cluster nem replicação).
