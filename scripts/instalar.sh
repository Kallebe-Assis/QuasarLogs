#!/bin/bash
# Instalador do Quasar Logs para Debian 12 (contêiner LXC ou VM).
#
# Uso (como root, dentro da pasta do pacote extraído):
#   bash instalar.sh                # interface na porta 7070
#   bash instalar.sh --porta 8080   # interface em outra porta
#
# Pela Central NQ: roda sem perguntas; a porta vem de NQ_PORT (cadastro do servidor) quando não há --porta.
#
# Pode rodar de novo sem perder nada: mantém senha do banco, dados e configurações.
# Cada etapa é conferida; o registro completo fica em /var/log/quasarlogs/instalar-*.log.
set -uo pipefail

PKG="$(cd "$(dirname "$0")" && pwd)"
. "$PKG/lib.sh" || { echo "lib.sh não encontrado em $PKG"; exit 1; }

PORTA=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --porta) PORTA="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,11p' "$0"; exit 0 ;;
    install|instalar) shift ;; # Centrais antigas passavam a ação como argumento
    *) echo "opção desconhecida: $1"; exit 1 ;;
  esac
done
# porta do cadastro do servidor na Central (NQ_PORT; 0/vazio = não informada)
[[ -z "$PORTA" && "${NQ_PORT:-0}" =~ ^[1-9][0-9]*$ ]] && PORTA="$NQ_PORT"
# reinstalação mantém a porta já configurada
[[ -z "$PORTA" && -f "$ENVF" ]] && PORTA="$(http_port)"
PORTA="${PORTA:-7070}"
[[ "$PORTA" =~ ^[0-9]+$ ]] && (( PORTA >= 1 && PORTA <= 65535 )) || { echo "porta inválida: $PORTA"; exit 1; }

[[ $EUID -eq 0 ]] || { echo "rode como root (use: su -)"; exit 1; }
init_log instalar "$@"
VERSAO="$(tr -d '[:space:]' < "$PKG/VERSION" 2>/dev/null)"
echo "${C_TIT}Quasar Logs ${VERSAO} — instalação${C_0}"
[[ -f "$ENVF" ]] && info "instalação anterior encontrada: será reinstalado mantendo dados e configurações"

# ---------------- 1. pré-checagem ----------------
precheck_sistema
titulo "Conferindo o pacote"
for f in bin/quasarlogs deploy/helper/ql-helper deploy/sudoers/quasarlogs deploy/systemd/quasarlogs.service \
         deploy/postgres/quasarlogs.conf atualizar.sh desinstalar.sh verificar.sh lib.sh VERSION; do
  [[ -s "$PKG/$f" ]] || abortar "pacote incompleto: falta $f (rode o instalar.sh de dentro do pacote gerado por scripts/build-release.sh — no GitHub, o workflow «Pacote» o anexa à Release build-<commit>)"
done
ok "pacote completo"
chmod 0755 "$PKG/bin/quasarlogs" "$PKG/deploy/helper/ql-helper" 2>/dev/null  # o pacote pode ter sido gerado/extraído sem o bit de execução
"$PKG/bin/quasarlogs" version >/dev/null 2>&1 && ok "binário roda nesta máquina ($("$PKG/bin/quasarlogs" version | awk '{print $3}'))" \
  || abortar "o binário do pacote não roda nesta máquina"
titulo "Conferindo rede e portas"
precheck_internet
precheck_porta "$PORTA" tcp "interface web"
precheck_porta 514 udp "syslog"
precheck_porta 514 tcp "syslog"
precheck_porta 10514 tcp "entrada interna do rsyslog"

# ---------------- 2. pacotes ----------------
titulo "Instalando pacotes do sistema"
export DEBIAN_FRONTEND=noninteractive
run_critico "lista de pacotes atualizada (apt-get update)" apt-get update -q
run_critico "pacotes instalados (rsyslog, postgresql, sudo...)" \
  apt-get install -y -q rsyslog postgresql postgresql-client sudo iproute2 ifupdown ca-certificates curl tzdata openssl bsdutils procps
for p in rsyslog postgresql postgresql-client sudo curl openssl bsdutils; do
  dpkg -s "$p" >/dev/null 2>&1 || abortar "o pacote $p não ficou instalado"
done
ok "todos os pacotes conferidos no dpkg"

# ---------------- 3. usuário e pastas ----------------
titulo "Criando usuário e pastas"
if id quasarlogs >/dev/null 2>&1; then ok "usuário quasarlogs já existe"
else run_critico "usuário de sistema quasarlogs criado" useradd --system --home-dir "$DATA" --shell /usr/sbin/nologin quasarlogs; fi
run_critico "pastas do programa" install -d -m 0755 "$APP" "$APP/bin"
run_critico "pastas de dados" install -d -m 0750 -o quasarlogs -g quasarlogs "$DATA" "$DATA/staging" "$DATA/backups"
run_critico "pasta de configuração" install -d -m 0750 -o root -g quasarlogs "$ETC"

# ---------------- 4. arquivos ----------------
titulo "Copiando o Quasar Logs $VERSAO"
if systemctl is-active --quiet quasarlogs; then run "serviço anterior parado para troca do binário" systemctl stop quasarlogs; fi
run_critico "binário instalado" install -m 0755 "$PKG/bin/quasarlogs" "$APP/bin/quasarlogs"
confere_sha "$PKG/bin/quasarlogs" "$APP/bin/quasarlogs" && ok "binário conferido (sha256)" || abortar "binário copiado diferente do pacote"
run_critico "helper de sistema instalado" install -m 0755 -o root -g root "$PKG/deploy/helper/ql-helper" "$APP/bin/ql-helper"
confere_sha "$PKG/deploy/helper/ql-helper" "$APP/bin/ql-helper" && ok "helper conferido (sha256)" || abortar "helper copiado diferente do pacote"
for s in instalar.sh atualizar.sh desinstalar.sh verificar.sh lib.sh; do
  install -m 0750 "$PKG/$s" "$APP/$s" || abortar "falha ao copiar $s"
done
cp "$PKG/VERSION" "$APP/VERSION"
ok "scripts de manutenção copiados para $APP"
run "atalho /usr/local/bin/quasarlogs" ln -sf "$APP/bin/quasarlogs" /usr/local/bin/quasarlogs
run_critico "regra sudo instalada" install -m 0440 "$PKG/deploy/sudoers/quasarlogs" "$SUDOERS"
if ! visudo -cf "$SUDOERS" >/dev/null 2>&1; then rm -f "$SUDOERS"; abortar "regra sudo inválida (removida)"; fi
ok "regra sudo validada (visudo)"

# ---------------- 5. banco ----------------
titulo "Preparando o PostgreSQL"
run "postgresql habilitado no boot" systemctl enable postgresql
run_critico "postgresql iniciado" systemctl start postgresql
PGVER="$(ls /etc/postgresql 2>/dev/null | sort -V | tail -1)"
[[ -n "$PGVER" && -d "/etc/postgresql/$PGVER/main/conf.d" ]] && ok "PostgreSQL $PGVER encontrado" || abortar "não encontrei /etc/postgresql/<versão>/main/conf.d"
run_critico "ajuste para 1 vCPU / 2 GB aplicado" install -m 0644 "$PKG/deploy/postgres/quasarlogs.conf" "/etc/postgresql/$PGVER/main/conf.d/quasarlogs.conf"
run_critico "postgresql reiniciado" systemctl restart postgresql
esperar "postgresql aceitando conexões" 60 pgq 'select 1' || abortar "o PostgreSQL não respondeu"
SB="$(pgq 'show shared_buffers')"
[[ "$SB" == 256MB ]] && ok "ajuste de memória ativo (shared_buffers=256MB)" || aviso "o ajuste de memória não foi carregado (shared_buffers=$SB)"

if [[ -f "$ENVF" ]] && grep -q '^QL_DATABASE_URL=' "$ENVF"; then
  DBPASS="$(env_get QL_DATABASE_URL | sed -E 's#.*://quasarlogs:([^@]+)@.*#\1#')"
  info "mantendo a senha do banco já existente"
else
  DBPASS="$(openssl rand -hex 24)"
  [[ ${#DBPASS} -eq 48 ]] && ok "senha nova do banco gerada" || abortar "falha ao gerar senha"
fi
if [[ "$(pgq "SELECT 1 FROM pg_roles WHERE rolname='quasarlogs'")" == 1 ]]; then
  run_critico "senha do usuário do banco atualizada" pg psql -qX -c "ALTER ROLE quasarlogs WITH LOGIN PASSWORD '$DBPASS'"
else
  run_critico "usuário do banco criado" pg psql -qX -c "CREATE ROLE quasarlogs WITH LOGIN PASSWORD '$DBPASS'"
fi
if [[ "$(pgq "SELECT 1 FROM pg_database WHERE datname='quasarlogs'")" == 1 ]]; then ok "banco quasarlogs já existe (dados mantidos)"
else run_critico "banco quasarlogs criado" pg createdb -O quasarlogs quasarlogs; fi
DBURL="postgres://quasarlogs:$DBPASS@127.0.0.1:5432/quasarlogs?sslmode=disable"
psql "$DBURL" -qtAXc 'select 1' >/dev/null 2>&1 && ok "login com o usuário do Quasar Logs funciona" || abortar "não consegui entrar no banco com o usuário quasarlogs"

# ---------------- 6. configuração de inicialização ----------------
titulo "Gravando a configuração de inicialização"
TRUST="$(env_get QL_TRUST_PROXY)"
LIC_ANTES="$(grep -E '^QL_(LICENSE_KEY|CENTRAL_URL|CENTRAL_PUBKEY)=' "$ENVF" 2>/dev/null)" # reinstalação mantém a licença
cat > "$ENVF.novo" <<EOF
# Configuração de inicialização do Quasar Logs (o resto se configura pela interface).
QL_DATABASE_URL=$DBURL
QL_HTTP_ADDR=:$PORTA
QL_INGEST_ADDR=127.0.0.1:10514
QL_DATA_DIR=$DATA
QL_HELPER=$APP/bin/ql-helper
QL_RSYSLOG_CONF=$RSYSLOG_CONF
QL_DISK_PATH=/
# Ative se a interface ficar atrás de um proxy reverso (aceita X-Forwarded-For/Proto)
QL_TRUST_PROXY=${TRUST:-false}
# Licença da Central NQ (gravada a partir de NQ_LICENSE_KEY, NQ_CENTRAL_URL e NQ_PUBLIC_KEY)
${LIC_ANTES}
EOF
[[ -s "$ENVF.novo" ]] || abortar "falha ao gravar $ENVF"
mv "$ENVF.novo" "$ENVF" && chown root:quasarlogs "$ENVF" && chmod 0640 "$ENVF"
[[ "$(stat -c '%U:%G:%a' "$ENVF")" == root:quasarlogs:640 ]] && ok "$ENVF gravado (porta $PORTA)" || abortar "permissões de $ENVF não ficaram certas"
gravar_licenca

# ---------------- 7. rsyslog ----------------
titulo "Configurando o rsyslog"
# o rsyslog não aceita carregar imudp/imtcp duas vezes: desativa cargas antigas fora do arquivo do Quasar Logs
for f in /etc/rsyslog.conf /etc/rsyslog.d/*.conf; do
  [[ -f "$f" && "$f" != "$RSYSLOG_CONF" ]] || continue
  if grep -qE '^\s*(module\(load="im(udp|tcp)"|\$ModLoad\s+im(udp|tcp)|input\(type="im(udp|tcp)"|\$(UDP|InputTCP)ServerRun)' "$f"; then
    cp -a "$f" "$f.antes-quasarlogs"
    sed -i -E 's/^(\s*)(module\(load="im(udp|tcp)".*|\$ModLoad\s+im(udp|tcp).*|input\(type="im(udp|tcp)".*|\$(UDP|InputTCP)ServerRun.*)$/\1# desativado pelo Quasar Logs: \2/' "$f"
    aviso "recepção UDP/TCP já configurada em $f: desativada (cópia em $f.antes-quasarlogs)"
  fi
done
if [[ ! -f "$RSYSLOG_CONF" ]]; then
  "$APP/bin/quasarlogs" rsyslog-config > "$RSYSLOG_CONF" 2>>"$QL_LOG" && [[ -s "$RSYSLOG_CONF" ]] \
    && ok "arquivo $RSYSLOG_CONF gerado (UDP/TCP 514)" || abortar "falha ao gerar $RSYSLOG_CONF"
else
  ok "mantendo $RSYSLOG_CONF existente (portas definidas pela interface)"
fi
run_critico "configuração do rsyslog validada (rsyslogd -N1)" rsyslogd -N1
run "rsyslog habilitado no boot" systemctl enable rsyslog
run_critico "rsyslog reiniciado" systemctl restart rsyslog
esperar "rsyslog escutando a porta de syslog" 15 bash -c "ss -lunpH | grep -q rsyslogd || ss -ltnpH | grep -q rsyslogd"

# ---------------- 8. serviço ----------------
titulo "Ativando o serviço"
run_critico "unidade systemd instalada" install -m 0644 "$PKG/deploy/systemd/quasarlogs.service" "$UNIT"
run_critico "systemd recarregado" systemctl daemon-reload
run "quasarlogs habilitado no boot" systemctl enable quasarlogs
run_critico "quasarlogs iniciado" systemctl restart quasarlogs
if ! esperar "interface respondendo em http://127.0.0.1:$PORTA" 90 curl -fsS -m 3 "http://127.0.0.1:$PORTA/api/v1/health"; then
  journalctl -u quasarlogs -n 15 --no-pager 2>/dev/null | sed 's/^/      /'
  abortar "o serviço não respondeu; veja: journalctl -u quasarlogs -n 80"
fi

# ---------------- 9. verificação final ----------------
verificar_instalacao "$VERSAO"

IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
URL="http://$IP"; [[ "$PORTA" != 80 ]] && URL="$URL:$PORTA"
if resumo; then
  echo
  echo "${C_OK}Quasar Logs $VERSAO instalado e verificado!${C_0}

  Interface:  $URL   (no primeiro acesso você cria o administrador)
  Syslog:     aponte os equipamentos para $IP porta 514 (UDP ou TCP)

  Verificar:  bash $APP/verificar.sh
  Atualizar:  bash $APP/atualizar.sh <pacote.tar.gz ou URL>
  Remover:    bash $APP/desinstalar.sh
  Senha:      quasarlogs reset-password USUARIO   (recupera o acesso)"
  exit 0
else
  echo
  echo "${C_ERR}A instalação terminou com erros. Corrija os itens acima e rode o instalador de novo (os dados são mantidos).${C_0}"
  exit 1
fi
