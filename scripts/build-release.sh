#!/bin/bash
# Gera o pacote de instalação (roda na máquina de desenvolvimento, inclusive no Git Bash do Windows).
#
#   bash scripts/build-release.sh
#   -> release/quasarlogs-<versão>-linux-amd64.tar.gz
#
# O pacote leva o binário pronto (com a interface embutida): o servidor do cliente não
# precisa de Go, Node nem do código-fonte.
set -euo pipefail
cd "$(dirname "$0")/.."

# VERSION guarda só MAIOR.MENOR (ex.: 0.2); o último número é a quantidade de commits, então cada commit
# publicado é uma versão maior que a anterior (0.2.9, 0.2.10, ...). Com 3 números no arquivo, vale ele.
BASE="$(tr -d '[:space:]' < VERSION)"
if [[ "$BASE" =~ ^[0-9]+\.[0-9]+$ ]]; then
  N="$(git rev-list --count HEAD 2>/dev/null || echo 0)"
  VERSION="$BASE.$N"
else
  VERSION="$BASE"
fi
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo dev)"
DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
NAME="quasarlogs-$VERSION-linux-amd64"
OUT="release/$NAME"

echo "==> Interface (web/)"
( cd web && { [[ -d node_modules ]] || npm ci; } && npm run build )

echo "==> Binário linux/amd64 $VERSION ($COMMIT)"
rm -rf "$OUT"; mkdir -p "$OUT/bin"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo.Version=$VERSION -X github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo.Commit=$COMMIT -X github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo.BuildDate=$DATE -X github.com/Kallebe-Assis/QuasarLogs/internal/license.Enforce=true" \
  -o "$OUT/bin/quasarlogs" ./cmd/quasarlogs

echo "==> Montando o pacote"
cp -r deploy "$OUT/deploy"
cp scripts/instalar.sh scripts/atualizar.sh scripts/desinstalar.sh scripts/verificar.sh scripts/lib.sh README.md "$OUT/"
echo "$VERSION" > "$OUT/VERSION"
# garante finais de linha Unix nos scripts (o Windows pode ter convertido)
find "$OUT" -type f \( -name '*.sh' -o -path '*/deploy/*' \) -exec sed -i 's/\r$//' {} +
( cd release && tar --owner=0 --group=0 -czf "$NAME.tar.gz" "$NAME" )
rm -rf "$OUT"
echo "Pronto: release/$NAME.tar.gz"
