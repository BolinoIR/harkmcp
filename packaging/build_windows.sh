#!/usr/bin/env bash
# Build the Windows package from Linux or macOS, no Windows machine or GitHub Actions needed.
#
#   bash packaging/build_windows.sh            # -> dist/harkmcp-win32-x64.vsix
#                                              #    dist/harkmcp-win32-x64-portable.zip
#
# It bundles the official Windows "embeddable" Python with every dependency
# (Windows wheels, resolved for Windows by uv), so nothing needs installing on the PC.
# Needs: curl, unzip, zip, python3 + pip, node + npm.
set -euo pipefail

PYVER=3.12.10
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$ROOT/build/win"
DIST="$ROOT/dist"
RT="$WORK/rt"
SP="$RT/python/Lib/site-packages"

command -v uv >/dev/null || python3 -m pip install -q uv
rm -rf "$WORK" && mkdir -p "$WORK/wheels" "$RT/python" "$DIST"

echo "==> embeddable Python $PYVER"
curl -sSfL -o "$WORK/embed.zip" "https://www.python.org/ftp/python/$PYVER/python-$PYVER-embed-amd64.zip"
unzip -q "$WORK/embed.zip" -d "$RT/python"
# sys.path: the stdlib zip, Lib\site-packages, and the folder holding the harkmcp package.
printf 'python312.zip\r\n.\r\nLib\\site-packages\r\n..\r\nimport site\r\n' > "$RT/python/python312._pth"

echo "==> resolve dependencies for Windows"
uv pip compile "$ROOT/pyproject.toml" --python-platform x86_64-pc-windows-msvc --python-version 3.12 \
  -q -o "$WORK/requirements-win.txt"

echo "==> wheels for the pure-Python packages that only ship source"
python3 -m pip wheel -q --no-deps -w "$WORK/wheels" pyautogui pyperclip pygetwindow pymsgbox pytweening pyscreeze pyrect

echo "==> install Windows wheels"
grep -v -i '^mouseinfo' "$WORK/requirements-win.txt" > "$WORK/req.txt"   # needs tkinter; pyautogui works without it
uv pip install -q --target "$SP" --python-platform x86_64-pc-windows-msvc --python-version 3.12 \
  --only-binary :all: --find-links "$WORK/wheels" --no-deps -r "$WORK/req.txt"
rm -rf "$SP/PyWin32.chm" "$SP/bin"

echo "==> harkmcp itself"
cp -r "$ROOT/harkmcp" "$RT/harkmcp"
find "$RT" -name __pycache__ -prune -exec rm -rf {} +
printf '@echo off\r\nrem harkmcp portable: run the server without installing Python.\r\n"%%~dp0python\\python.exe" -m harkmcp %%*\r\n' > "$RT/harkmcp.cmd"

echo "==> portable zip"
rm -f "$DIST/harkmcp-win32-x64-portable.zip"
(cd "$RT" && zip -qr "$DIST/harkmcp-win32-x64-portable.zip" .)

echo "==> VS Code extension"
cd "$ROOT/vscode"
npm ci --silent --no-audit --no-fund
npm run -s compile
rm -rf bin && mkdir -p bin && cp -r "$RT" bin/win32-x64
npx vsce package --target win32-x64 -o "$DIST/harkmcp-win32-x64.vsix"
rm -rf bin

ls -lh "$DIST"
