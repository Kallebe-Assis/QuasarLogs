#!/bin/bash
# Verifica a saúde do Quasar Logs e do contêiner, sem alterar nada.
#
#   bash /opt/quasarlogs/verificar.sh            verificação completa (inclui teste ponta a ponta)
#   bash /opt/quasarlogs/verificar.sh --rapido   pula o envio do syslog de teste
#
# Código de saída: 0 = tudo ok (pode haver avisos), 1 = há erros. Serve para monitoramento (cron/Zabbix).
set -uo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib.sh" 2>/dev/null || . /opt/quasarlogs/lib.sh 2>/dev/null || { echo "lib.sh não encontrado"; exit 1; }
[[ $EUID -eq 0 ]] || { echo "rode como root"; exit 1; }

RAPIDO=0
[[ "${1:-}" == --rapido ]] && RAPIDO=1
init_log verificar "$@"
# mantém só os 30 registros de verificação mais recentes
ls -1t "$LOGDIR"/verificar-*.log 2>/dev/null | tail -n +31 | xargs -r rm -f

[[ -x "$APP/bin/quasarlogs" && -f "$ENVF" ]] || { echo "Quasar Logs não está instalado"; exit 1; }
echo "${C_TIT}Quasar Logs $(cat "$APP/VERSION" 2>/dev/null) — verificação de saúde ($(date '+%d/%m/%Y %H:%M'))${C_0}"

if [[ $RAPIDO -eq 1 ]]; then
  verificar_fluxo() { info "teste ponta a ponta pulado (--rapido)"; }
fi
verificar_instalacao

titulo "Dados"
URL="$(env_get QL_DATABASE_URL)"
info "tamanho do banco: $(psql "$URL" -qtAXc "select pg_size_pretty(pg_database_size(current_database()))" 2>/dev/null)"
info "partições de logs: $(psql "$URL" -qtAXc "select count(*) from pg_inherits where inhparent='logs'::regclass" 2>/dev/null)"
info "logs na última hora: $(psql "$URL" -qtAXc "select count(*) from logs where received_at > now() - interval '1 hour'" 2>/dev/null)"
info "equipamentos autorizados: $(psql "$URL" -qtAXc "select count(*) from devices where enabled" 2>/dev/null)"
DEF="$(psql "$URL" -qtAXc "select count(*) from logs_default" 2>/dev/null)"
[[ "${DEF:-0}" -eq 0 ]] && ok "nenhum log caiu fora das partições diárias" || aviso "$DEF log(s) na partição padrão (relógio de algum equipamento/servidor errado?)"
AMANHA="logs_p$(date -u -d tomorrow +%Y%m%d)"
[[ "$(psql "$URL" -qtAXc "select to_regclass('$AMANHA') is not null" 2>/dev/null)" == t ]] \
  && ok "partição de amanhã já criada ($AMANHA)" || aviso "a partição de amanhã ($AMANHA) ainda não existe (a manutenção cria a cada 10 min)"

titulo "Alterações pendentes"
if [[ -f "$ROOTST/net-backup/pending" ]]; then
  systemctl is-active --quiet quasarlogs-net-rollback.timer && aviso "troca de rede aguardando confirmação (volta sozinha se não confirmar)" \
    || erro "troca de rede sem confirmar e sem o desfazer agendado: rode $APP/bin/ql-helper net-rollback ou confirme pela interface"
else ok "nenhuma troca de rede pendente"; fi
if [[ -f "$ROOTST/port-backup/porta-anterior" ]]; then
  systemctl is-active --quiet quasarlogs-port-rollback.timer && aviso "troca de porta aguardando confirmação" \
    || erro "troca de porta sem confirmar e sem o desfazer agendado: rode $APP/bin/ql-helper port-rollback"
else ok "nenhuma troca de porta pendente"; fi
systemctl is-enabled --quiet quasarlogs-boot-check 2>/dev/null && ok "desfazer no boot habilitado" || aviso "unidade quasarlogs-boot-check não habilitada (rode o instalar.sh de novo)"

resumo
