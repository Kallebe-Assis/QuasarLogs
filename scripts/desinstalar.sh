#!/bin/bash
# Remove o Quasar Logs.
#
#   bash /opt/quasarlogs/desinstalar.sh             pergunta o modo
#   bash /opt/quasarlogs/desinstalar.sh --simples   remove o programa; mantém banco, logs e configurações
#   bash /opt/quasarlogs/desinstalar.sh --completa  apaga TUDO (pede para digitar APAGAR)
#
# Na remoção completa é feita antes uma cópia das configurações (sem os logs) em /root.
# Os pacotes rsyslog e PostgreSQL continuam instalados (podem ser usados por outras coisas).
# Depois de remover, cada item é conferido.
set -uo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib.sh" 2>/dev/null || { echo "lib.sh não encontrado em $HERE"; exit 1; }
[[ $EUID -eq 0 ]] || { echo "rode como root"; exit 1; }

MODO="${1:-}"
init_log desinstalar "$@"
PORTA="$(http_port)"

titulo "O que está instalado"
systemctl list-unit-files quasarlogs.service >/dev/null 2>&1 && [[ -f "$UNIT" ]] && info "serviço quasarlogs: $(systemctl is-active quasarlogs 2>/dev/null)" || info "serviço quasarlogs: não encontrado"
[[ -d "$APP" ]] && info "programa: $APP ($(cat "$APP/VERSION" 2>/dev/null || echo '?'))" || info "programa: não encontrado"
TEM_BANCO=0
if [[ "$(pgq "SELECT 1 FROM pg_database WHERE datname='quasarlogs'")" == 1 ]]; then
  TEM_BANCO=1
  info "banco quasarlogs: $(pgq "select pg_size_pretty(pg_database_size('quasarlogs'))")"
else
  info "banco quasarlogs: não encontrado"
fi
[[ -d "$DATA" ]] && info "dados: $DATA"
[[ -d "$ETC" ]] && info "configuração: $ETC"
[[ -f "$RSYSLOG_CONF" ]] && info "rsyslog: $RSYSLOG_CONF"

# Sem terminal (Central NQ, cron): não dá para perguntar — remoção simples (mantém banco, logs e configurações).
if [[ -z "$MODO" && ! -t 0 ]]; then
  MODO=--simples
  info "sem terminal para perguntar: remoção simples (para apagar tudo, rode com --completa)"
fi
if [[ "$MODO" == uninstall ]]; then MODO=--simples; fi # Centrais antigas passavam a ação como argumento
if [[ -z "$MODO" ]]; then
  echo
  echo "Como deseja remover o Quasar Logs?"
  echo "  1) Simples  — remove o programa; mantém banco, logs e configurações (dá para reinstalar depois)"
  echo "  2) Completa — apaga também o banco de dados, todos os logs e as configurações"
  read -rp "Escolha [1/2]: " op
  case "$op" in 1) MODO=--simples ;; 2) MODO=--completa ;; *) echo "opção inválida"; exit 1 ;; esac
fi
case "$MODO" in --simples|--completa) ;; *) echo "use --simples ou --completa"; exit 1 ;; esac
log "modo: $MODO"

if [[ "$MODO" == --completa ]]; then
  echo
  echo "${C_ERR}ATENÇÃO: todos os logs coletados e as configurações serão apagados. Não há como desfazer.${C_0}"
  read -rp "Digite APAGAR para confirmar: " conf
  [[ "$conf" == APAGAR ]] || { echo "cancelado"; log "cancelado pelo usuário"; exit 1; }
  if [[ $TEM_BANCO -eq 1 ]]; then
    titulo "Cópia de segurança antes de apagar"
    BK="/root/quasarlogs-config-$(date +%Y%m%d-%H%M%S).sql.gz"
    if (cd / && sudo -u postgres pg_dump --exclude-table-data='logs*' quasarlogs 2>>"$QL_LOG") | gzip > "$BK" && gzip -t "$BK"; then
      chmod 600 "$BK"; ok "configurações salvas em $BK (sem os logs)"
    else
      rm -f "$BK"
      read -rp "A cópia de segurança falhou. Continuar mesmo assim? (digite SIM): " c2
      [[ "$c2" == SIM ]] || { echo "cancelado"; exit 1; }
      aviso "remoção feita sem cópia de segurança"
    fi
  fi
fi

# ---------------- remoção ----------------
titulo "Parando e removendo o serviço"
# troca de rede ainda sem confirmar: desfaz agora (depois o helper não existe mais para o timer chamar)
if [[ -f "$ROOTST/net-backup/pending" && -x "$APP/bin/ql-helper" ]]; then
  run "troca de rede não confirmada desfeita" "$APP/bin/ql-helper" net-rollback
fi
systemctl disable quasarlogs-boot-check >/dev/null 2>&1
rm -f "$BOOTUNIT"
if systemctl is-active --quiet quasarlogs; then run "serviço parado" systemctl stop quasarlogs; fi
systemctl disable quasarlogs >/dev/null 2>&1
[[ -f "$UNIT" ]] && run "unidade systemd removida" rm -f "$UNIT"
run "systemd recarregado" systemctl daemon-reload
systemctl reset-failed quasarlogs >/dev/null 2>&1
systemctl stop quasarlogs-net-rollback.timer quasarlogs-port-rollback.timer >/dev/null 2>&1

titulo "Removendo a configuração do rsyslog"
[[ -f "$RSYSLOG_CONF" ]] && run "arquivo $RSYSLOG_CONF removido" rm -f "$RSYSLOG_CONF"
# a fila em disco do rsyslog só sai na remoção completa (na simples ela guarda logs ainda não gravados)
[[ "$MODO" == --completa ]] && rm -f /var/spool/rsyslog/quasarlogs_fila* 2>/dev/null
for f in /etc/rsyslog.conf /etc/rsyslog.d/*.conf; do
  if [[ -f "$f.antes-quasarlogs" ]]; then
    run "configuração original restaurada: $f" mv "$f.antes-quasarlogs" "$f"
  fi
done
if rsyslogd -N1 >/dev/null 2>&1; then
  run "rsyslog reiniciado sem o Quasar Logs" systemctl restart rsyslog
else
  erro "a configuração restante do rsyslog é inválida (rsyslogd -N1); confira /etc/rsyslog.conf"
fi

titulo "Removendo o programa"
[[ -f "$SUDOERS" ]] && run "regra sudo removida" rm -f "$SUDOERS"
rm -f /usr/local/bin/quasarlogs
[[ -d "$APP" ]] && run "pasta $APP removida" rm -rf "$APP"
rm -rf "$ROOTST/net-backup" "$ROOTST/port-backup" "$ROOTST/update" 2>/dev/null

if [[ "$MODO" == --completa ]]; then
  titulo "Apagando banco de dados e dados"
  if [[ $TEM_BANCO -eq 1 ]]; then
    run "banco quasarlogs apagado" pg dropdb --if-exists quasarlogs
  fi
  [[ "$(pgq "SELECT 1 FROM pg_roles WHERE rolname='quasarlogs'")" == 1 ]] && run "usuário do banco apagado" pg psql -qX -c "DROP ROLE IF EXISTS quasarlogs"
  if ls /etc/postgresql/*/main/conf.d/quasarlogs.conf >/dev/null 2>&1; then
    run "ajuste do PostgreSQL removido" bash -c 'rm -f /etc/postgresql/*/main/conf.d/quasarlogs.conf'
    run "postgresql reiniciado com a configuração padrão" systemctl restart postgresql
  fi
  [[ -d "$DATA" ]] && run "pasta $DATA apagada" rm -rf "$DATA"
  [[ -d "$ETC" ]] && run "pasta $ETC apagada" rm -rf "$ETC"
  [[ -d "$ROOTST" ]] && run "pasta $ROOTST (cópias de segurança) apagada" rm -rf "$ROOTST"
  [[ -d "$LOGDIR" ]] && info "registros dos scripts mantidos em $LOGDIR (apague à mão se quiser)"
  id quasarlogs >/dev/null 2>&1 && run "usuário de sistema quasarlogs apagado" userdel quasarlogs
fi

# ---------------- conferência ----------------
titulo "Conferindo a remoção"
[[ ! -f "$UNIT" ]] && ok "unidade systemd não existe mais" || erro "a unidade $UNIT ainda existe"
! pgrep -x quasarlogs >/dev/null && ok "nenhum processo quasarlogs rodando" || erro "ainda há processo quasarlogs rodando"
[[ -z "$(porta_dono "$PORTA" tcp)" || "$(porta_dono "$PORTA" tcp)" != quasarlogs ]] && ok "porta $PORTA liberada" || erro "a porta $PORTA continua com o quasarlogs"
[[ -z "$(porta_dono 10514 tcp)" ]] && ok "porta interna 10514 liberada" || erro "a porta 10514 continua ocupada"
[[ ! -d "$APP" ]] && ok "programa removido" || erro "$APP ainda existe"
[[ ! -f "$SUDOERS" ]] && ok "regra sudo removida" || erro "$SUDOERS ainda existe"
[[ ! -f "$RSYSLOG_CONF" ]] && ok "configuração do rsyslog removida" || erro "$RSYSLOG_CONF ainda existe"
systemctl is-active --quiet rsyslog && ok "rsyslog continua funcionando para o sistema" || aviso "rsyslog não está ativo (confira: systemctl status rsyslog)"
rsyslogd -N1 >/dev/null 2>&1 && ok "configuração restante do rsyslog válida" || erro "configuração restante do rsyslog inválida"
systemctl is-active --quiet postgresql && ok "PostgreSQL continua funcionando" || aviso "PostgreSQL não está ativo"
if [[ "$MODO" == --completa ]]; then
  [[ "$(pgq "SELECT 1 FROM pg_database WHERE datname='quasarlogs'")" != 1 ]] && ok "banco apagado" || erro "o banco quasarlogs ainda existe"
  [[ "$(pgq "SELECT 1 FROM pg_roles WHERE rolname='quasarlogs'")" != 1 ]] && ok "usuário do banco apagado" || erro "o usuário de banco quasarlogs ainda existe"
  [[ ! -d "$DATA" && ! -d "$ETC" ]] && ok "dados e configurações apagados" || erro "$DATA ou $ETC ainda existem"
  ! id quasarlogs >/dev/null 2>&1 && ok "usuário de sistema apagado" || erro "o usuário quasarlogs ainda existe"
else
  [[ $TEM_BANCO -eq 0 || "$(pgq "SELECT 1 FROM pg_database WHERE datname='quasarlogs'")" == 1 ]] && ok "banco mantido (reinstalar recupera tudo)" || erro "o banco deveria ter sido mantido"
  [[ ! -d "$ETC" ]] || ok "configuração mantida em $ETC"
fi

echo
if [[ -e /etc/network/.pve-ignore.interfaces ]]; then
  aviso "a rede foi alterada pelo Quasar Logs: apague /etc/network/.pve-ignore.interfaces se quiser que o Proxmox volte a gerenciar o IP"
fi
if resumo; then
  echo; echo "${C_OK}Quasar Logs removido ($MODO).${C_0}"; exit 0
fi
exit 1
