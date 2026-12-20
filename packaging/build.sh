#!/usr/bin/env bash
# Build harkmcp.exe and the VS Code extension on any OS with Go and Node.
# No Windows machine or GitHub Actions needed: Go cross-compiles the Windows exe.
#
#   bash packaging/build.sh
#     dist/harkmcp-<os>-<arch>.vsix        VS Code extensions with the server inside
#     dist/harkmcp-cli-<os>-<arch>.zip|tar.gz  the CLI for any terminal (Windows, Linux, macOS)
#     dist/install.ps1                     Windows CLI installer (PowerShell)
#     dist/harkmcp-android-arm64.tar.gz + termux-install.sh   Android (Termux)
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
VERSION="$(node -p "require('$ROOT/vscode/package.json').version")"
mkdir -p "$DIST"

echo "==> harkmcp.exe $VERSION"
mkdir -p "$ROOT/build/win32-x64"
(cd "$ROOT/server" && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$ROOT/build/win32-x64/harkmcp.exe" .)

echo "==> cloudflared.exe"
CF="$ROOT/build/cloudflared.exe"
mkdir -p "$ROOT/build"
[ -f "$CF" ] || curl -sSfL -o "$CF" https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-windows-amd64.exe

echo "==> VS Code extension"
cd "$ROOT/vscode"
npm ci --silent --no-audit --no-fund
rm -rf out && npm run -s compile
rm -rf bin && mkdir bin
cp "$ROOT/build/win32-x64/harkmcp.exe" "$CF" bin/
npx vsce package --target win32-x64 -o "$DIST/harkmcp-win32-x64.vsix"
rm -rf bin

echo "==> VS Code extension (Linux / macOS)"
for t in linux-x64:linux/amd64 linux-arm64:linux/arm64 darwin-x64:darwin/amd64 darwin-arm64:darwin/arm64; do
  target=${t%%:*}; goos=${t#*:}; goos=${goos%/*}; goarch=${t##*/}
  (cd "$ROOT/server" && CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$ROOT/build/$target/harkmcp" .)
  rm -rf bin && mkdir bin && cp "$ROOT/build/$target/harkmcp" bin/ && chmod +x bin/harkmcp
  npx vsce package --target "$target" -o "$DIST/harkmcp-$target.vsix"
  rm -rf bin
done

echo "==> Android / Termux CLI"
mkdir -p "$ROOT/build/android-arm64"
(cd "$ROOT/server" && CGO_ENABLED=0 GOOS=android GOARCH=arm64 \
  go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$ROOT/build/android-arm64/harkmcp" .)
cp "$ROOT/packaging/termux-install.sh" "$DIST/termux-install.sh"
tar -C "$ROOT/build/android-arm64" -czf "$DIST/harkmcp-android-arm64.tar.gz" harkmcp

echo "==> standalone CLI (any terminal, no VS Code)"
rm -f "$DIST"/harkmcp-cli-* "$DIST/harkmcp.exe" "$DIST/harkmcp-windows-x64.zip" "$DIST"/harkmcp-{linux,darwin}-*.tar.gz
for t in windows-x64:windows/amd64 windows-arm64:windows/arm64 linux-x64:linux/amd64 linux-arm64:linux/arm64 darwin-x64:darwin/amd64 darwin-arm64:darwin/arm64; do
  target=${t%%:*}; goos=${t#*:}; goos=${goos%/*}; goarch=${t##*/}
  out="$ROOT/build/cli-$target"; rm -rf "$out"; mkdir -p "$out"
  exe=harkmcp; [ "$goos" = windows ] && exe=harkmcp.exe
  (cd "$ROOT/server" && CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$out/$exe" .)
  sed "s/VERSION/$VERSION/" "$ROOT/packaging/cli-readme.txt" > "$out/README.txt"
  if [ "$goos" = windows ]; then
    [ "$goarch" = amd64 ] && cp "$CF" "$out/cloudflared.exe"
    (cd "$out" && zip -q "$DIST/harkmcp-cli-$target.zip" ./*)
  else
    chmod +x "$out/$exe"
    tar -C "$out" -czf "$DIST/harkmcp-cli-$target.tar.gz" "$exe" README.txt
  fi
done
cp "$ROOT/packaging/install.ps1" "$DIST/install.ps1"
ls -lh "$DIST"
