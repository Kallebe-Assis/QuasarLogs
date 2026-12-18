#!/bin/bash
# lib.sh — funções comuns dos scripts do Quasar Logs (instalar, atualizar, desinstalar, verificar).
#
# Cada etapa passa por run/run_critico: o comando roda, a saída vai para o log, o código de saída
# é conferido e o resultado aparece na tela (✔ ok, ! aviso, ✘ erro). No fim, resumo() mostra a contagem
# e devolve 1 se houve erro. O log completo fica em /var/log/quasarlogs/.

APP=/opt/quasarlogs
DATA=/var/lib/quasarlogs
ROOTST=/var/lib/quasarlogs-root   # só o root altera: cópias de segurança, desfazer de rede/porta, atualização
BACKUPS=$ROOTST/backups
BOOTUNIT=/etc/systemd/system/quasarlogs-boot-check.service
ETC=/etc/quasarlogs
ENVF=$ETC/quasarlogs.env
RSYSLOG_CONF=/etc/rsyslog.d/10-quasarlogs.conf
UNIT=/etc/systemd/system/quasarlogs.service
SUDOERS=/etc/sudoers.d/quasarlogs
LOGDIR=/var/log/quasarlogs

OKS=0; WARNS=0; FAILS=0
WARN_LIST=(); FAIL_LIST=()
QL_LOG=/dev/null

if [[ -t 1 ]]; then
  C_OK=$'\e[32m'; C_WARN=$'\e[33m'; C_ERR=$'\e[31m'; C_TIT=$'\e[1;36m'; C_DIM=$'\e[2m'; C_0=$'\e[0m'
else
  C_OK=""; C_WARN=""; C_ERR=""; C_TIT=""; C_DIM=""; C_0=""
fi

# ---------------- registro ----------------

init_log() {
  mkdir -p "$LOGDIR" 2>/dev/null && chmod 750 "$LOGDIR" 2>/dev/null
  QL_LOG="$LOGDIR/$1-$(date +%Y%m%d-%H%M%S).log"
  : > "$QL_LOG" 2>/dev/null || QL_LOG=/dev/null
  log "===== $1 iniciado por $(id -un) em $(hostname) — $(date -R)"
  log "argumentos: ${*:2}"
}
log()    { echo "[$(date '+%F %T')] $*" >> "$QL_LOG"; }
titulo() { echo; echo "${C_TIT}==> $*${C_0}"; log "==> $*"; }
info()   { echo "    ${C_DIM}$*${C_0}"; log "INFO: $*"; }
ok()     { OKS=$((OKS + 1)); echo "  ${C_OK}✔${C_0} $*"; log "OK: $*"; }
aviso()  { WARNS=$((WARNS + 1)); WARN_LIST+=("$*"); echo "  ${C_WARN}!${C_0} $*"; log "AVISO: $*"; }
erro()   { FAILS=$((FAILS + 1)); FAIL_LIST+=("$*"); echo "  ${C_ERR}✘${C_0} $*"; log "ERRO: $*"; }

resumo() {
  echo
  echo "${C_TIT}==> Resumo${C_0}"
  echo "  ${C_OK}${OKS} verificação(ões) ok${C_0}, ${C_WARN}${WARNS} aviso(s)${C_0}, ${C_ERR}${FAILS} erro(s)${C_0}"
  local x
  for x in "${WARN_LIST[@]}"; do echo "  ${C_WARN}! $x${C_0}"; done
  for x in "${FAIL_LIST[@]}"; do echo "  ${C_ERR}✘ $x${C_0}"; done
  [[ "$QL_LOG" != /dev/null ]] && echo "  Log completo: $QL_LOG"
  log "RESUMO: ok=$OKS avisos=$WARNS erros=$FAILS"
  [[ $FAILS -eq 0 ]]
}

abortar() {
  erro "$*"
  echo
  echo "${C_ERR}Processo interrompido. Nada além do que aparece acima como ✔ foi alterado.${C_0}"
  resumo
  exit 1
}

# run "descrição" comando args...   — roda, registra a saída e confere o código de saída
run() {
  local desc="$1"; shift
  log "\$ $*"
  local out rc
  out="$("$@" 2>&1)"; rc=$?
  [[ -n "$out" ]] && printf '%s\n' "$out" >> "$QL_LOG"
  if [[ $rc -eq 0 ]]; then
    ok "$desc"
  else
    erro "$desc (código de saída $rc)"
    printf '%s\n' "$out" | tail -n 6 | sed 's/^/      /'
  fi
  return $rc
}

# run_critico: se falhar, interrompe tudo
run_critico() { run "$@" || abortar "etapa obrigatória falhou: $1"; }

# esperar "descrição" segundos comando args...   — repete até dar certo ou o tempo acabar
esperar() {
  local desc="$1" max="$2"; shift 2
  local i
  for ((i = 0; i < max; i++)); do
    if "$@" >/dev/null 2>&1; then ok "$desc (${i}s)"; return 0; fi
    sleep 1
  done
  erro "$desc: não aconteceu em ${max}s"
  return 1
}

# checa "descrição" comando args...   — como run, mas sem mostrar saída (testes de verdadeiro/falso)
checa() {
  local desc="$1"; shift
  if "$@" >/dev/null 2>&1; then ok "$desc"; return 0; fi
  erro "$desc"; return 1
}

confere_sha() { # origem destino
  [[ -f "$1" && -f "$2" ]] && [[ "$(sha256sum < "$1")" == "$(sha256sum < "$2")" ]]
}

pg() { (cd / && sudo -u postgres "$@"); }
pgq() { pg psql -qtAX -d "${2:-postgres}" -c "$1" 2>/dev/null; }

env_get() { grep -E "^$1=" "$ENVF" 2>/dev/null | head -1 | cut -d= -f2-; }
http_port() { local a; a="$(env_get QL_HTTP_ADDR)"; a="${a##*:}"; echo "${a:-7070}"; }

# env_put CHAVE VALOR: troca (ou acrescenta) uma linha CHAVE=VALOR em $ENVF, mantendo as permissões.
env_put() {
  local tmp="$ENVF.tmp.$$"
  awk -v k="$1" -v v="$2" 'BEGIN{d=0} index($0, k"=")==1 {print k"="v; d=1; next} {print} END{if(!d) print k"="v}' "$ENVF" > "$tmp" \
    && cat "$tmp" > "$ENVF" && rm -f "$tmp"
}

# Licença da Central NQ (o Quasar Logs só funciona com a licença liberada): a Central manda NQ_LICENSE_KEY,
# NQ_CENTRAL_URL e NQ_PUBLIC_KEY ao instalar e ao atualizar. Grava em $ENVF como QL_LICENSE_KEY, QL_CENTRAL_URL e
# QL_CENTRAL_PUBKEY; o que não veio fica como estava. Sem chave, o pacote oficial abre bloqueado.
gravar_licenca() {
  local mudou=0
  if [[ -n "${NQ_LICENSE_KEY:-}" ]]; then env_put QL_LICENSE_KEY "$NQ_LICENSE_KEY"; mudou=1; fi
  if [[ -n "${NQ_CENTRAL_URL:-}" ]]; then env_put QL_CENTRAL_URL "$NQ_CENTRAL_URL"; mudou=1; fi
  if [[ -n "${NQ_PUBLIC_KEY:-}" ]]; then env_put QL_CENTRAL_PUBKEY "$NQ_PUBLIC_KEY"; mudou=1; fi
  local k c p
  k="$(env_get QL_LICENSE_KEY)"; c="$(env_get QL_CENTRAL_URL)"; p="$(env_get QL_CENTRAL_PUBKEY)"
  if [[ ${#k} -eq 32 && -n "$c" && -n "$p" ]]; then
    [[ $mudou -eq 1 ]] && ok "licença da Central NQ gravada (chave ${k:0:4}…, Central $c)" || ok "licença da Central NQ já configurada (Central $c)"
    if curl -fsS -m 8 -o /dev/null "${c%/}/agent/v1/pubkey" 2>>"$QL_LOG"; then ok "Central NQ acessível deste servidor"
    else aviso "a Central NQ ($c) não respondeu deste servidor: sem contato por 72 h o Quasar Logs bloqueia"; fi
  else
    aviso "sem licença da Central NQ (chave, endereço ou chave pública): o Quasar Logs vai abrir BLOQUEADO. Instale/atualize pela Central NQ, ou rode com NQ_LICENSE_KEY=… NQ_CENTRAL_URL=… NQ_PUBLIC_KEY=… na frente do comando"
  fi
}

# porta_ocupada PORTA tcp|udp  -> imprime o nome do processo que escuta, vazio se livre
porta_dono() {
  local flag=-ltnpH; [[ "$2" == udp ]] && flag=-lunpH
  ss $flag "sport = :$1" 2>/dev/null | grep -o 'users:(("[^"]*"' | head -1 | cut -d'"' -f2
}

# ---------------- pré-checagem do contêiner ----------------

precheck_sistema() {
  titulo "Verificando o servidor/contêiner"
  [[ $EUID -eq 0 ]] && ok "executando como root" || abortar "rode como root (use: su -)"

  if [[ -r /etc/os-release ]]; then
    . /etc/os-release
    if [[ "${ID:-}" == debian && "${VERSION_ID:-}" == 12 ]]; then ok "sistema: ${PRETTY_NAME}"
    elif [[ "${ID:-}" == debian || "${ID_LIKE:-}" == *debian* ]]; then aviso "sistema ${PRETTY_NAME:-?}: testado só no Debian 12"
    else abortar "sistema ${PRETTY_NAME:-desconhecido} não suportado (precisa de Debian/apt)"; fi
  else
    abortar "não encontrei /etc/os-release"
  fi
  command -v apt-get >/dev/null || abortar "apt-get não encontrado"
  [[ "$(ps -p 1 -o comm= 2>/dev/null)" == systemd ]] && ok "systemd é o init (PID 1)" || abortar "o systemd não é o init deste sistema"
  [[ "$(uname -m)" == x86_64 ]] && ok "arquitetura x86_64" || abortar "arquitetura $(uname -m) não suportada (pacote é amd64)"

  local virt; virt="$(systemd-detect-virt 2>/dev/null || echo none)"
  case "$virt" in
    lxc) ok "rodando em contêiner LXC" ;;
    none) ok "rodando direto no hardware/VM sem detecção" ;;
    *) ok "virtualização detectada: $virt" ;;
  esac
  if [[ -r /proc/self/uid_map ]] && ! grep -qE '^\s*0\s+0\s' /proc/self/uid_map; then
    info "LXC não privilegiado (recomendado)"
  fi

  local cpus ram_mb disk_mb
  cpus="$(nproc 2>/dev/null || echo 1)"
  ok "CPUs disponíveis: $cpus"
  ram_mb=$(( $(awk '/MemTotal/ {print $2}' /proc/meminfo) / 1024 ))
  if (( ram_mb >= 1800 )); then ok "memória: ${ram_mb} MB"
  elif (( ram_mb >= 900 )); then aviso "memória: ${ram_mb} MB (recomendado 2048 MB)"
  else abortar "memória insuficiente: ${ram_mb} MB (mínimo 1 GB)"; fi
  disk_mb=$(df -Pm / | awk 'NR==2 {print $4}')
  if (( disk_mb >= 15000 )); then ok "disco livre: $((disk_mb / 1024)) GB"
  elif (( disk_mb >= 3000 )); then aviso "disco livre: $((disk_mb / 1024)) GB (recomendado 50 GB para os logs)"
  else abortar "disco livre insuficiente: ${disk_mb} MB (mínimo 3 GB)"; fi

  if [[ "$(timedatectl show -p NTPSynchronized --value 2>/dev/null)" == yes ]]; then ok "relógio sincronizado (NTP)"
  else aviso "relógio sem sincronização NTP confirmada (no LXC vale o relógio do Proxmox; o webhook tolera 5 min)"; fi
}

# precheck_internet: só é chamada quando falta algum pacote. Sem DNS/internet não interrompe aqui (pode haver um
# proxy do apt ou espelho local): quem decide é o apt-get update logo depois.
precheck_internet() {
  if getent hosts deb.debian.org >/dev/null 2>&1; then ok "DNS resolve deb.debian.org"
  else aviso "não resolvo deb.debian.org (sem internet?): o apt só funciona com proxy ou espelho local"; fi
  if pgrep -x 'apt-get|apt|dpkg|unattended-upgr' >/dev/null 2>&1; then
    aviso "outro processo do apt está rodando; aguardando até 2 min"
    local i; for i in $(seq 1 120); do pgrep -x 'apt-get|apt|dpkg|unattended-upgr' >/dev/null 2>&1 || break; sleep 1; done
    pgrep -x 'apt-get|apt|dpkg|unattended-upgr' >/dev/null 2>&1 && abortar "o apt continua ocupado por outro processo"
  fi
  ok "apt livre"
}

# precheck_porta PORTA tcp|udp "uso"   — falha se outro programa (não o Quasar Logs/rsyslog) ocupa a porta
precheck_porta() {
  local dono; dono="$(porta_dono "$1" "$2")"
  if [[ -z "$dono" ]]; then ok "porta $1/$2 livre ($3)"
  elif [[ "$dono" == quasarlogs || "$dono" == rsyslogd ]]; then ok "porta $1/$2 já é do $dono ($3)"
  else abortar "porta $1/$2 ocupada por '$dono' ($3). Libere a porta ou use outra"; fi
}

# ---------------- verificação completa da instalação ----------------

# verificar_instalacao [versão esperada]
verificar_instalacao() {
  local esperada="${1:-}"
  local porta; porta="$(http_port)"

  titulo "Verificando arquivos e permissões"
  local p
  for p in rsyslog postgresql sudo; do checa "pacote $p instalado" dpkg -s "$p"; done
  checa "usuário de sistema quasarlogs existe" id quasarlogs
  checa "binário $APP/bin/quasarlogs executável" test -x "$APP/bin/quasarlogs"
  local v; v="$("$APP/bin/quasarlogs" version 2>/dev/null | awk '{print $3}')"
  if [[ -z "$v" ]]; then erro "o binário não respondeu a 'quasarlogs version'"
  elif [[ -n "$esperada" && "$v" != "$esperada" ]]; then erro "versão instalada $v, esperada $esperada"
  else ok "versão do binário: $v"; fi
  [[ "$(stat -c '%U:%a' "$APP/bin/ql-helper" 2>/dev/null)" == root:755 ]] && ok "helper pertence ao root (755)" || erro "permissões do helper erradas: $(stat -c '%U:%a' "$APP/bin/ql-helper" 2>&1)"
  [[ "$(stat -c '%a' "$SUDOERS" 2>/dev/null)" == 440 ]] && visudo -cf "$SUDOERS" >/dev/null 2>&1 && ok "regra sudo válida" || erro "arquivo $SUDOERS ausente ou inválido"
  checa "serviço pode chamar o helper via sudo" sudo -u quasarlogs sudo -n -l "$APP/bin/ql-helper"
  [[ "$(stat -c '%U:%G:%a' "$ENVF" 2>/dev/null)" == root:quasarlogs:640 ]] && ok "configuração $ENVF protegida (640)" || erro "permissões de $ENVF erradas: $(stat -c '%U:%G:%a' "$ENVF" 2>&1)"
  [[ -n "$(env_get QL_DATABASE_URL)" ]] && ok "QL_DATABASE_URL definida" || erro "QL_DATABASE_URL ausente em $ENVF"
  [[ "$(stat -c '%U' "$DATA" 2>/dev/null)" == quasarlogs ]] && ok "pasta de dados $DATA" || erro "pasta $DATA ausente ou com dono errado"

  titulo "Verificando o PostgreSQL"
  checa "serviço postgresql ativo" systemctl is-active --quiet postgresql
  local url; url="$(env_get QL_DATABASE_URL)"
  if psql "$url" -qtAXc 'select 1' >/dev/null 2>&1; then ok "login do Quasar Logs no banco funciona"
  else erro "não consegui entrar no banco com a senha de $ENVF"; fi
  local sb; sb="$(pgq 'show shared_buffers')"
  [[ "$sb" == 256MB ]] && ok "ajuste de memória do PostgreSQL aplicado (shared_buffers=$sb)" || aviso "shared_buffers=$sb (esperado 256MB; ajuste do Quasar Logs não carregou)"
  local mig; mig="$(psql "$url" -qtAXc 'select count(*) from schema_migrations' 2>/dev/null)"
  [[ "${mig:-0}" -ge 1 ]] && ok "migrações aplicadas: $mig" || erro "tabela de migrações vazia ou ausente"
  local hoje; hoje="logs_p$(date -u +%Y%m%d)"
  [[ "$(psql "$url" -qtAXc "select to_regclass('$hoje') is not null" 2>/dev/null)" == t ]] && ok "partição de hoje ($hoje) existe" || erro "partição de hoje ($hoje) não existe"

  titulo "Verificando o rsyslog"
  checa "serviço rsyslog ativo" systemctl is-active --quiet rsyslog
  checa "rsyslog habilitado no boot" systemctl is-enabled --quiet rsyslog
  checa "arquivo $RSYSLOG_CONF existe" test -s "$RSYSLOG_CONF"
  checa "configuração do rsyslog válida (rsyslogd -N1)" rsyslogd -N1
  local udp tcp
  udp="$(grep -o 'imudp" port="[0-9]*' "$RSYSLOG_CONF" 2>/dev/null | grep -o '[0-9]*$')"
  tcp="$(grep -o 'imtcp" port="[0-9]*' "$RSYSLOG_CONF" 2>/dev/null | grep -o '[0-9]*$')"
  [[ -n "$udp" ]] && { [[ "$(porta_dono "$udp" udp)" == rsyslogd ]] && ok "rsyslog escutando UDP $udp" || erro "rsyslog não está escutando UDP $udp"; }
  [[ -n "$tcp" ]] && { [[ "$(porta_dono "$tcp" tcp)" == rsyslogd ]] && ok "rsyslog escutando TCP $tcp" || erro "rsyslog não está escutando TCP $tcp"; }
  [[ -z "$udp$tcp" ]] && erro "nenhuma porta de recebimento configurada no rsyslog"
  local fila; fila="$(du -cb /var/spool/rsyslog/quasarlogs_fila* 2>/dev/null | tail -1 | cut -f1)"
  if [[ "${fila:-0}" -gt 1048576 ]]; then aviso "fila em disco do rsyslog com $((fila / 1048576)) MB (o Quasar Logs está atrasado ou parado)"
  else ok "fila em disco do rsyslog vazia/pequena"; fi

  titulo "Verificando o serviço Quasar Logs"
  checa "serviço quasarlogs ativo" systemctl is-active --quiet quasarlogs
  checa "quasarlogs habilitado no boot" systemctl is-enabled --quiet quasarlogs
  local nr; nr="$(systemctl show -p NRestarts --value quasarlogs 2>/dev/null)"
  [[ "${nr:-0}" -le 3 ]] && ok "sem reinícios em série (NRestarts=${nr:-0})" || aviso "o serviço reiniciou ${nr} vezes (veja: journalctl -u quasarlogs)"
  [[ "$(porta_dono "$porta" tcp)" == quasarlogs ]] && ok "interface web escutando na porta $porta" || erro "nada do Quasar Logs escutando na porta $porta"
  local ing; ing="$(env_get QL_INGEST_ADDR)"; ing="${ing##*:}"
  [[ "$(porta_dono "${ing:-10514}" tcp)" == quasarlogs ]] && ok "entrada interna do rsyslog escutando (${ing:-10514})" || erro "entrada interna ${ing:-10514} não está escutando"
  local h; h="$(curl -fsS -m 5 "http://127.0.0.1:$porta/api/v1/health" 2>/dev/null)"
  [[ "$h" == *'"ok":true'* ]] && ok "API saudável: $h" || erro "API não respondeu saudável: ${h:-sem resposta}"
  curl -fsS -m 5 "http://127.0.0.1:$porta/" 2>/dev/null | grep -q 'id="root"' && ok "interface web carrega" || erro "a interface web não carregou"
  local errs; errs="$(journalctl -u quasarlogs --since '-15min' -p err --no-pager -q 2>/dev/null | wc -l)"
  [[ "$errs" -eq 0 ]] && ok "sem erros no journal nos últimos 15 min" || aviso "$errs linha(s) de erro no journal (journalctl -u quasarlogs -p err)"

  verificar_fluxo
  verificar_recursos
}

# envia um syslog de teste e confere se ele passou por rsyslog -> quasarlogs -> banco
FLUXO_OK=0
verificar_fluxo() {
  FLUXO_OK=0
  titulo "Teste ponta a ponta: syslog → rsyslog → Quasar Logs → banco"
  local url; url="$(env_get QL_DATABASE_URL)"
  local udp tcp marca opt port
  udp="$(grep -o 'imudp" port="[0-9]*' "$RSYSLOG_CONF" 2>/dev/null | grep -o '[0-9]*$')"
  tcp="$(grep -o 'imtcp" port="[0-9]*' "$RSYSLOG_CONF" 2>/dev/null | grep -o '[0-9]*$')"
  if [[ -n "$udp" ]]; then opt=-d; port=$udp; elif [[ -n "$tcp" ]]; then opt=-T; port=$tcp; else erro "sem porta para o teste"; return 1; fi
  command -v logger >/dev/null || { aviso "comando logger ausente; teste ponta a ponta pulado"; return 0; }
  marca="QLTESTE-$(date +%s)-$RANDOM"
  if ! logger -n 127.0.0.1 -P "$port" $opt -t quasarlogs-teste "mensagem de verificação $marca" 2>>"$QL_LOG"; then
    erro "não consegui enviar o syslog de teste para 127.0.0.1:$port"; return 1
  fi
  ok "syslog de teste enviado para a porta $port ($marca)"
  local q="select (exists(select 1 from unknown_sources where last_message like '%$marca%')
            or exists(select 1 from logs where received_at > now() - interval '10 minutes' and message like '%$marca%'))"
  local i achou=f
  for i in $(seq 1 30); do
    achou="$(psql "$url" -qtAXc "$q" 2>/dev/null)"
    [[ "$achou" == t ]] && break
    sleep 1
  done
  if [[ "$achou" == t ]]; then
    ok "mensagem chegou ao banco em ~${i}s (coleta funcionando)"
    FLUXO_OK=1
    psql "$url" -qtAXc "delete from unknown_sources where ip='127.0.0.1' and last_message like '%$marca%'" >/dev/null 2>&1
    # se 127.0.0.1 for um equipamento autorizado, a mensagem foi para a tabela de logs: apaga também (cron/Zabbix
    # rodando a verificação toda hora não pode encher os logs de testes)
    psql "$url" -qtAXc "delete from logs where received_at > now() - interval '10 minutes' and program='quasarlogs-teste' and message like '%$marca%'" >/dev/null 2>&1
  else
    erro "a mensagem de teste não chegou ao banco em 30s (veja rsyslog e journalctl -u quasarlogs)"
    return 1
  fi
}

verificar_recursos() {
  titulo "Saúde do contêiner"
  local used; used=$(df -P / | awk 'NR==2 {gsub("%",""); print $5}')
  if (( used < 80 )); then ok "disco em ${used}% de uso"
  elif (( used < 90 )); then aviso "disco em ${used}% de uso"
  else erro "disco em ${used}% de uso (a proteção de disco vai apagar os dias mais antigos)"; fi
  local avail total
  avail=$(( $(awk '/MemAvailable/ {print $2}' /proc/meminfo) / 1024 ))
  total=$(( $(awk '/MemTotal/ {print $2}' /proc/meminfo) / 1024 ))
  if (( avail * 100 / total >= 15 )); then ok "memória disponível: ${avail} de ${total} MB"
  else aviso "pouca memória disponível: ${avail} de ${total} MB"; fi
  local load cpus; load="$(cut -d' ' -f1 /proc/loadavg)"; cpus="$(nproc)"
  if awk -v l="$load" -v c="$cpus" 'BEGIN{exit !(l <= c*1.5)}'; then ok "carga da CPU: $load (CPUs: $cpus)"
  else aviso "carga da CPU alta: $load para $cpus CPU(s)"; fi
  local sw; sw="$(awk '/SwapTotal/ {t=$2} /SwapFree/ {f=$2} END {print (t>0) ? int((t-f)*100/t) : 0}' /proc/meminfo)"
  (( sw < 50 )) && ok "swap em ${sw}%" || aviso "swap em ${sw}% (memória apertada)"
  if [[ "$(timedatectl show -p NTPSynchronized --value 2>/dev/null)" == yes ]]; then ok "relógio sincronizado"; else aviso "relógio sem NTP confirmado"; fi
  local oom; oom="$(journalctl -k --since '-24h' --no-pager -q 2>/dev/null | grep -ci 'out of memory')"
  [[ "${oom:-0}" -eq 0 ]] && ok "nenhum 'out of memory' nas últimas 24 h" || aviso "$oom ocorrência(s) de falta de memória nas últimas 24 h"
}

# migra_pastas_antigas: versões até 0.2.0 guardavam cópias, desfazer e atualização dentro de /var/lib/quasarlogs
# (pasta do serviço). O que era do root sai de lá: os dumps de configuração vão para $BACKUPS; o resto é apagado
# (não dá para confiar em arquivos que o serviço podia alterar).
migra_pastas_antigas() {
  local d=$DATA/backups
  if [[ -d "$d" && ! -L "$d" ]]; then
    find "$d" -maxdepth 1 -type f -name 'config-*.sql.gz' -exec install -m 0600 -o root -g root {} "$BACKUPS/" \; 2>/dev/null
    rm -rf "$d"
    info "cópias antigas movidas para $BACKUPS"
  fi
  rm -rf "$DATA/net-backup" "$DATA/port-backup" 2>/dev/null
  # andamento de uma atualização pela interface: se ela está rodando AGORA (é ela que chamou este script), o
  # registro vai para a pasta nova e a antiga vira um atalho para ela, para a tela continuar acompanhando e o
  # resultado final cair no lugar certo. mv na mesma partição mantém o arquivo aberto: o registro segue crescendo.
  d=$DATA/update
  if [[ -d "$d" && ! -L "$d" ]]; then
    # só migra se o registro antigo for o da atualização em curso (o helper novo já grava direto na pasta nova)
    if systemctl is-active --quiet quasarlogs-update 2>/dev/null && [[ -f "$d/inicio" ]] \
       && { [[ ! -e "$ROOTST/update/inicio" ]] || [[ "$d/inicio" -nt "$ROOTST/update/inicio" ]]; }; then
      rm -rf "$ROOTST/update"; install -d -m 0755 -o root -g root "$ROOTST/update"
      find "$d" -maxdepth 1 -type f \( -name inicio -o -name alvo -o -name saida.log \) -exec mv -f {} "$ROOTST/update/" \;
      chown root:root "$ROOTST/update"/* 2>/dev/null; chmod 0644 "$ROOTST/update"/* 2>/dev/null
      rm -rf "$d" && ln -s "$ROOTST/update" "$d"
    else
      rm -rf "$d"
    fi
  elif [[ -L "$d" ]] && ! systemctl is-active --quiet quasarlogs-update 2>/dev/null; then
    rm -f "$d"
  fi
  return 0
}
