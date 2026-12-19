#!/usr/bin/env bash
# Build harkmcp.exe and the VS Code extension on any OS with Go and Node.
# No Windows machine or GitHub Actions needed: Go cross-compiles the Windows exe.
#
#   bash packaging/build.sh
#     dist/harkmcp.exe                     the server (single file, no runtime needed)
#     dist/harkmcp-win32-x64.vsix          VS Code extension with harkmcp.exe + cloudflared.exe inside
#     dist/harkmcp-windows-x64.zip         harkmcp.exe + cloudflared.exe, for use without VS Code
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
VERSION="$(node -p "require('$ROOT/vscode/package.json').version")"
mkdir -p "$DIST"

echo "==> harkmcp.exe $VERSION"
(cd "$ROOT/server" && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$DIST/harkmcp.exe" .)

echo "==> cloudflared.exe"
CF="$ROOT/build/cloudflared.exe"
mkdir -p "$ROOT/build"
[ -f "$CF" ] || curl -sSfL -o "$CF" https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-windows-amd64.exe

echo "==> VS Code extension"
cd "$ROOT/vscode"
npm ci --silent --no-audit --no-fund
rm -rf out && npm run -s compile
rm -rf bin && mkdir bin
cp "$DIST/harkmcp.exe" "$CF" bin/
npx vsce package --target win32-x64 -o "$DIST/harkmcp-win32-x64.vsix"
rm -rf bin

echo "==> standalone zip"
rm -f "$DIST/harkmcp-windows-x64.zip"
(cd "$DIST" && cp "$CF" cloudflared.exe && zip -q harkmcp-windows-x64.zip harkmcp.exe cloudflared.exe && rm cloudflared.exe)
ls -lh "$DIST"
