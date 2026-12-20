#!/usr/bin/env bash
# Publica a versão do wails.json como Release no GitHub, com os instaladores de build/bin/Instaladores/
# e o SHA256SUMS (o botão Atualizar recusa instalar sem ele). Rode depois dos builds.
#   scripts/release.sh                 # publica
#   scripts/release.sh --rascunho      # cria como rascunho (não aparece no Atualizar)
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
VERSION=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["info"]["productVersion"])' "$ROOT/wails.json")
DIR="$ROOT/build/bin/Instaladores"
cd "$DIR"
TAG="v${VERSION}"
# O CI cria a Release com o .exe ao enviar a tag: aqui baixa esse .exe e junta os builds locais (.deb, .apk)
EXISTE=0; gh release view "$TAG" >/dev/null 2>&1 && EXISTE=1
[ $EXISTE = 1 ] && [ ! -f Terminalz-amd64-installer.exe ] && gh release download "$TAG" -p Terminalz-amd64-installer.exe
ARQS=()
for f in "openterminal_${VERSION}_amd64.deb" Terminalz-amd64-installer.exe "Terminalz-${VERSION}.apk"; do
  [ -f "$f" ] && ARQS+=("$f") || echo "aviso: $f não encontrado (fica fora da Release)" >&2
done
[ ${#ARQS[@]} -gt 0 ] || { echo "nenhum instalador em $DIR" >&2; exit 1; }
sha256sum "${ARQS[@]}" > SHA256SUMS
cat SHA256SUMS
EXTRA=()
[ "${1:-}" = "--rascunho" ] && EXTRA+=(--draft)
NOTAS="$ROOT/build/bin/notas-v${VERSION}.md"
[ -f "$NOTAS" ] || printf 'Terminalz %s\n\nFork do OpenHost, de Emerson (EmersonRicard0). Ver AUTORIZACAO.md.\n' "$VERSION" > "$NOTAS"
if [ $EXISTE = 1 ]; then gh release upload "$TAG" "${ARQS[@]}" SHA256SUMS --clobber; exit 0; fi
gh release create "$TAG" "${ARQS[@]}" SHA256SUMS --title "Terminalz ${VERSION}" --notes-file "$NOTAS" "${EXTRA[@]}"
