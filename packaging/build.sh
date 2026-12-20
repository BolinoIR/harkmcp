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

echo "==> VS Code extension (Linux / macOS)"
for t in linux-x64:linux/amd64 linux-arm64:linux/arm64 darwin-x64:darwin/amd64 darwin-arm64:darwin/arm64; do
  target=${t%%:*}; goos=${t#*:}; goos=${goos%/*}; goarch=${t##*/}
  (cd "$ROOT/server" && CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$ROOT/build/$target/harkmcp" .)
  rm -rf bin && mkdir bin && cp "$ROOT/build/$target/harkmcp" bin/ && chmod +x bin/harkmcp
  npx vsce package --target "$target" -o "$DIST/harkmcp-$target.vsix"
  rm -rf bin
  tar -C "$ROOT/build/$target" -czf "$DIST/harkmcp-$target.tar.gz" harkmcp
done

echo "==> Android / Termux CLI"
mkdir -p "$ROOT/build/android-arm64"
(cd "$ROOT/server" && CGO_ENABLED=0 GOOS=android GOARCH=arm64 \
  go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$ROOT/build/android-arm64/harkmcp" .)
cp "$ROOT/packaging/termux-install.sh" "$DIST/termux-install.sh"
tar -C "$ROOT/build/android-arm64" -czf "$DIST/harkmcp-android-arm64.tar.gz" harkmcp

echo "==> standalone zip"
rm -f "$DIST/harkmcp-windows-x64.zip"
(cd "$DIST" && cp "$CF" cloudflared.exe && zip -q harkmcp-windows-x64.zip harkmcp.exe cloudflared.exe && rm cloudflared.exe)
ls -lh "$DIST"
