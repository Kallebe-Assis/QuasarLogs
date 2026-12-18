#!/bin/bash
# Atualiza o Quasar Logs sem perder dados nem configurações.
#
# Uso (como root):
#   bash /opt/quasarlogs/atualizar.sh quasarlogs-0.2.0-linux-amd64.tar.gz
#   bash /opt/quasarlogs/atualizar.sh https://.../quasarlogs-0.2.0-linux-amd64.tar.gz
#   bash atualizar.sh            # rodando de dentro de um pacote novo já extraído
#   bash /opt/quasarlogs/atualizar.sh --reverter   # volta manualmente para a versão salva antes da última atualização
#
# Se a conexão SSH cair no meio, a atualização continua até o fim (o registro fica em /var/log/quasarlogs).
# Se for interrompida com Ctrl+C durante a troca, volta sozinha para a versão anterior.
#
# Antes de trocar: confere o pacote, a saúde atual, faz cópia das configurações do banco (sem os logs)
# e dos arquivos do programa. Depois de trocar: verifica tudo de novo; se o serviço não subir, se a API
# não ficar saudável ou se a coleta parar de funcionar, volta sozinho para a versão anterior.
set -uo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib.sh" 2>/dev/null || . /opt/quasarlogs/lib.sh 2>/dev/null || { echo "lib.sh não encontrado"; exit 1; }

[[ $EUID -eq 0 ]] || { echo "rode como root"; exit 1; }
trap "" HUP # queda do SSH não interrompe a atualização

ARQS=(bin/quasarlogs bin/ql-helper instalar.sh atualizar.sh desinstalar.sh verificar.sh lib.sh VERSION)

# restaura os arquivos salvos em $1 (pasta arquivos-*) e sobe o serviço
restaurar_arquivos() {
  local src="$1" f
  systemctl stop quasarlogs >/dev/null 2>&1
  for f in "${ARQS[@]}"; do
    [[ -e "$src/$f" ]] && cp -a "$src/$f" "$APP/$f"
  done
  [[ -f "$src/quasarlogs.service" ]] && cp -a "$src/quasarlogs.service" "$UNIT"
  [[ -f "$src/sudoers" ]] && cp -a "$src/sudoers" "$SUDOERS"
  if [[ -f "$src/postgres.conf" && -n "${PGCONF:-}" ]] && ! confere_sha "$src/postgres.conf" "$PGCONF"; then
    install -m 0644 -o root -g root "$src/postgres.conf" "$PGCONF" && systemctl restart postgresql
  fi
  systemctl daemon-reload
  systemctl reset-failed quasarlogs >/dev/null 2>&1
  confere_sha "$src/bin/quasarlogs" "$APP/bin/quasarlogs" && ok "arquivos de $(basename "$src") restaurados" || erro "falha ao restaurar os arquivos"
  run "serviço iniciado" systemctl start quasarlogs
  esperar "versão restaurada respondendo" 60 curl -fsS -m 3 "http://127.0.0.1:$(http_port)/api/v1/health"
}

# ---------------- modo manual: --reverter ----------------
if [[ "${1:-}" == --reverter ]]; then
  init_log atualizar-reverter "$@"
  ULT="$(ls -1dt "$BACKUPS"/arquivos-* 2>/dev/null | head -1)"
  [[ -n "$ULT" && -x "$ULT/bin/quasarlogs" ]] || { echo "nenhuma cópia de versão anterior em $BACKUPS"; exit 1; }
  PGCONF="/etc/postgresql/$(ls /etc/postgresql 2>/dev/null | sort -V | tail -1)/main/conf.d/quasarlogs.conf"
  echo "${C_TIT}Voltando para a versão salva em $ULT ($("$ULT/bin/quasarlogs" version 2>/dev/null | awk '{print $3}'))${C_0}"
  echo "Versão instalada agora: $("$APP/bin/quasarlogs" version 2>/dev/null | awk '{print $3}')"
  read -rp "Confirmar? (s/N): " c
  [[ "$c" =~ ^[sS] ]] || { echo "cancelado"; exit 1; }
  titulo "Restaurando"
  restaurar_arquivos "$ULT"
  verificar_instalacao
  resumo
  exit $?
fi

# ---------------- modo "recebi um pacote": extrai e roda o atualizar.sh da versão nova ----------------
if [[ $# -ge 1 ]]; then
  init_log atualizar-pacote "$@"
  SRC="$1"
  TMP="$(mktemp -d /tmp/quasarlogs-pacote.XXXXXX)"
  trap 'rm -rf "$TMP"' EXIT # até passar o controle para o atualizador do pacote
  titulo "Obtendo o pacote"
  if [[ "$SRC" =~ ^https?:// ]]; then
    run_critico "download de $SRC" curl -fL --retry 3 -m 600 -o "$TMP/pacote.tar.gz" "$SRC"
  else
    [[ -f "$SRC" ]] || abortar "arquivo não encontrado: $SRC"
    run_critico "pacote copiado" cp "$SRC" "$TMP/pacote.tar.gz"
  fi
  run_critico "pacote íntegro (gzip -t)" gzip -t "$TMP/pacote.tar.gz"
  run_critico "pacote extraído" tar -xzf "$TMP/pacote.tar.gz" -C "$TMP"
  NEW="$(find "$TMP" -mindepth 2 -maxdepth 2 -name atualizar.sh | head -1)"
  [[ -n "$NEW" ]] && ok "atualizador da versão nova encontrado" || abortar "pacote inválido (sem atualizar.sh)"
  trap - EXIT
  # o atualizador da versão nova assume este processo (sinais chegam direto nele) e apaga a pasta temporária no fim
  QL_PKG_TMP="$TMP" exec bash "$NEW"
fi
[[ -n "${QL_PKG_TMP:-}" && "$QL_PKG_TMP" == /tmp/quasarlogs-pacote.* ]] && trap 'rm -rf "$QL_PKG_TMP"' EXIT

# ---------------- atualização a partir de um pacote extraído ----------------
PKG="$HERE"
init_log atualizar
[[ "$PKG" != "$APP" ]] || { echo "informe o pacote novo: bash $APP/atualizar.sh <arquivo.tar.gz ou URL>"; exit 1; }
NOVA="$(tr -d '[:space:]' < "$PKG/VERSION" 2>/dev/null)"
ATUAL="$("$APP/bin/quasarlogs" version 2>/dev/null | awk '{print $3}')"
echo "${C_TIT}Quasar Logs — atualização de ${ATUAL:-?} para ${NOVA:-?}${C_0}"

titulo "Conferindo a instalação atual"
[[ -x "$APP/bin/quasarlogs" && -f "$ENVF" ]] && ok "Quasar Logs instalado em $APP" || abortar "Quasar Logs não está instalado (use instalar.sh)"
PORTA="$(http_port)"
DBURL="$(env_get QL_DATABASE_URL)"
checa "postgresql ativo" systemctl is-active --quiet postgresql || abortar "o PostgreSQL precisa estar no ar para a cópia de segurança"
psql "$DBURL" -qtAXc 'select 1' >/dev/null 2>&1 && ok "banco acessível" || abortar "não consegui acessar o banco com $ENVF"
SAUDE_ANTES=0
if curl -fsS -m 5 "http://127.0.0.1:$PORTA/api/v1/health" 2>/dev/null | grep -q '"ok":true'; then ok "versão atual saudável"; SAUDE_ANTES=1
else aviso "a versão atual não está respondendo (a atualização segue; a verificação final dirá se resolveu)"; fi
FLUXO_ANTES=0
if [[ $SAUDE_ANTES -eq 1 ]]; then verificar_fluxo && FLUXO_ANTES=1; fi
LIVRE=$(df -Pm "$DATA" | awk 'NR==2 {print $4}')
(( LIVRE >= 500 )) && ok "espaço livre para a atualização: ${LIVRE} MB" || abortar "pouco espaço em disco (${LIVRE} MB; mínimo 500 MB)"

titulo "Conferindo o pacote novo"
for f in bin/quasarlogs deploy/helper/ql-helper deploy/sudoers/quasarlogs deploy/systemd/quasarlogs.service \
         instalar.sh atualizar.sh desinstalar.sh verificar.sh lib.sh VERSION; do
  [[ -s "$PKG/$f" ]] || abortar "pacote incompleto: falta $f"
done
ok "pacote completo"
chmod 0755 "$PKG/bin/quasarlogs" "$PKG/deploy/helper/ql-helper" 2>/dev/null  # o pacote pode ter sido gerado/extraído sem o bit de execução
VBIN="$("$PKG/bin/quasarlogs" version 2>/dev/null | awk '{print $3}')"
[[ -n "$VBIN" ]] && ok "binário novo roda nesta máquina (versão $VBIN)" || abortar "o binário do pacote não roda nesta máquina"
[[ "$VBIN" == "$NOVA" ]] && ok "versão do binário confere com o arquivo VERSION" || aviso "binário diz $VBIN e VERSION diz $NOVA"
bash -n "$PKG/deploy/helper/ql-helper" && ok "helper novo sem erro de sintaxe" || abortar "helper do pacote com erro de sintaxe"
if [[ -n "$ATUAL" && "$ATUAL" != dev ]] && [[ "$(printf '%s\n%s\n' "$ATUAL" "$NOVA" | sort -V | head -1)" == "$NOVA" && "$ATUAL" != "$NOVA" ]]; then
  aviso "a versão nova ($NOVA) é MAIS ANTIGA que a instalada ($ATUAL); o banco pode ter migrações que ela não conhece"
fi

# ---------------- cópias de segurança ----------------
titulo "Cópias de segurança"
TS="$(date +%Y%m%d-%H%M%S)"
# cópias numa pasta só do root: o serviço não pode trocar o que a volta automática restaura
install -d -m 0755 -o root -g root "$ROOTST" && install -d -m 0700 -o root -g root "$BACKUPS" \
  || abortar "não consegui criar $BACKUPS"
migra_pastas_antigas
BK="$BACKUPS/config-antes-de-$NOVA-$TS.sql.gz"
if (cd / && sudo -u postgres pg_dump --exclude-table-data='logs*' quasarlogs 2>>"$QL_LOG") | gzip > "$BK" && gzip -t "$BK" && [[ $(stat -c %s "$BK") -gt 1000 ]]; then
  ok "configurações do banco salvas ($(du -h "$BK" | cut -f1)): $BK"
else
  rm -f "$BK"; abortar "a cópia das configurações do banco falhou"
fi
ARQ="$BACKUPS/arquivos-$ATUAL-$TS"
mkdir -p "$ARQ"
for f in bin/quasarlogs bin/ql-helper instalar.sh atualizar.sh desinstalar.sh verificar.sh lib.sh VERSION; do
  [[ -e "$APP/$f" ]] && { mkdir -p "$ARQ/$(dirname "$f")"; cp -a "$APP/$f" "$ARQ/$f"; }
done
cp -a "$UNIT" "$ARQ/quasarlogs.service" 2>/dev/null
cp -a "$SUDOERS" "$ARQ/sudoers" 2>/dev/null
PGCONF="/etc/postgresql/$(ls /etc/postgresql 2>/dev/null | sort -V | tail -1)/main/conf.d/quasarlogs.conf"
[[ -f "$PGCONF" ]] && cp -a "$PGCONF" "$ARQ/postgres.conf"
confere_sha "$APP/bin/quasarlogs" "$ARQ/bin/quasarlogs" && ok "arquivos da versão atual salvos em $ARQ" || abortar "a cópia dos arquivos atuais falhou"
ls -1dt "$BACKUPS"/config-*.sql.gz 2>/dev/null | tail -n +11 | xargs -r rm -f
ls -1dt "$BACKUPS"/arquivos-* 2>/dev/null | tail -n +4 | xargs -r rm -rf
ls -1t "$LOGDIR"/instalar-*.log "$LOGDIR"/atualizar-*.log 2>/dev/null | tail -n +21 | xargs -r rm -f
info "mantidas as 10 últimas cópias do banco e as 3 últimas dos arquivos"

reverter() {
  titulo "Voltando para a versão anterior ($ATUAL)"
  trap - INT TERM
  restaurar_arquivos "$ARQ"
  if curl -fsS -m 3 "http://127.0.0.1:$PORTA/api/v1/health" >/dev/null 2>&1; then
    echo "${C_WARN}Atualização desfeita: a versão $ATUAL voltou a rodar.${C_0}"
  else
    echo "${C_ERR}A versão anterior também não respondeu. Veja: journalctl -u quasarlogs -n 80${C_0}"
  fi
  echo "Cópia das configurações do banco feita antes da atualização: $BK"
  echo "(os logs não foram tocados; a versão anterior funciona com o banco como está, salvo aviso nas notas da versão)"
  resumo
  exit 1
}

# ---------------- troca ----------------
titulo "Trocando os arquivos"
trap 'echo; erro "atualização interrompida no meio da troca"; reverter' INT TERM
info "durante a troca o rsyslog guarda os logs na fila dele; nada se perde"
run "serviço parado" systemctl stop quasarlogs
esperar "processo encerrado" 30 bash -c '! pgrep -x quasarlogs' || reverter
install -m 0755 "$PKG/bin/quasarlogs" "$APP/bin/quasarlogs" && confere_sha "$PKG/bin/quasarlogs" "$APP/bin/quasarlogs" \
  && ok "binário novo instalado e conferido (sha256)" || { erro "falha ao instalar o binário"; reverter; }
install -m 0755 -o root -g root "$PKG/deploy/helper/ql-helper" "$APP/bin/ql-helper" && confere_sha "$PKG/deploy/helper/ql-helper" "$APP/bin/ql-helper" \
  && ok "helper novo instalado e conferido" || { erro "falha ao instalar o helper"; reverter; }
for s in instalar.sh atualizar.sh desinstalar.sh verificar.sh lib.sh; do install -m 0750 "$PKG/$s" "$APP/$s" || { erro "falha ao copiar $s"; reverter; }; done
cp "$PKG/VERSION" "$APP/VERSION"
ok "scripts de manutenção atualizados"
gravar_licenca # chave da Central NQ (vem da Central na atualização; mantém a atual se não vier)
install -m 0440 "$PKG/deploy/sudoers/quasarlogs" "$SUDOERS" && visudo -cf "$SUDOERS" >/dev/null 2>&1 \
  && ok "regra sudo atualizada e validada" || { erro "regra sudo inválida"; reverter; }
install -m 0644 "$PKG/deploy/systemd/quasarlogs.service" "$UNIT" && systemctl daemon-reload \
  && ok "unidade systemd atualizada" || { erro "falha na unidade systemd"; reverter; }
if [[ -f "$PKG/deploy/systemd/quasarlogs-boot-check.service" ]]; then
  install -m 0644 "$PKG/deploy/systemd/quasarlogs-boot-check.service" "$BOOTUNIT" && systemctl daemon-reload \
    && systemctl enable quasarlogs-boot-check >/dev/null 2>&1 && ok "desfazer no boot (rede/porta sem confirmar) instalado" \
    || aviso "não consegui instalar a unidade quasarlogs-boot-check"
fi
PGVER="$(ls /etc/postgresql 2>/dev/null | sort -V | tail -1)"
if [[ -f "$PKG/deploy/postgres/quasarlogs.conf" && -n "$PGVER" ]] && ! confere_sha "$PKG/deploy/postgres/quasarlogs.conf" "/etc/postgresql/$PGVER/main/conf.d/quasarlogs.conf"; then
  install -m 0644 "$PKG/deploy/postgres/quasarlogs.conf" "/etc/postgresql/$PGVER/main/conf.d/quasarlogs.conf"
  run "ajuste do PostgreSQL atualizado (reinício)" systemctl restart postgresql
  esperar "postgresql aceitando conexões" 60 pgq 'select 1' || reverter
fi

titulo "Iniciando a versão nova"
R0="$(systemctl show -p NRestarts --value quasarlogs 2>/dev/null || echo 0)"
run "serviço iniciado" systemctl start quasarlogs || reverter
# espera a API; desiste antes se o serviço entrar em ciclo de reinícios (falha ao subir)
subiu() {
  curl -fsS -m 3 "http://127.0.0.1:$PORTA/api/v1/health" >/dev/null 2>&1 && return 0
  local n; n="$(systemctl show -p NRestarts --value quasarlogs 2>/dev/null || echo 0)"
  if (( n - R0 >= 3 )); then erro "o serviço novo caiu $((n - R0)) vezes seguidas ao subir"; return 2; fi
  return 1
}
OKSUBIU=0
for ((i = 0; i < 120; i++)); do
  subiu; rc=$?
  [[ $rc -eq 0 ]] && { ok "versão nova respondendo (${i}s; migrações do banco aplicadas)"; OKSUBIU=1; break; }
  [[ $rc -eq 2 ]] && break
  sleep 1
done
[[ $OKSUBIU -eq 1 ]] || {
  [[ $rc -ne 2 ]] && erro "a versão nova não respondeu em 120s"
  journalctl -u quasarlogs -n 15 --no-pager 2>/dev/null | sed 's/^/      /'
  reverter
}
sleep 3
systemctl is-active --quiet quasarlogs && ok "serviço continua ativo após a subida" || reverter
trap - INT TERM # versão nova no ar: daqui em diante só verificação

# ---------------- verificação ----------------
verificar_instalacao "$NOVA"
if [[ $FLUXO_ANTES -eq 1 && $FLUXO_OK -eq 0 ]]; then
  erro "a coleta funcionava antes e parou depois da atualização"
  reverter
fi

if resumo; then
  echo; echo "${C_OK}Quasar Logs atualizado para $NOVA e verificado.${C_0}"
  exit 0
fi
echo; echo "${C_WARN}A versão $NOVA está no ar, mas a verificação apontou erros (acima). Rode: bash $APP/verificar.sh${C_0}"
exit 1
