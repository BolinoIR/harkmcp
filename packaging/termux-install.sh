#!/data/data/com.termux/files/usr/bin/bash
# Install harkmcp in Termux (Android, arm64):
#   curl -fsSL https://github.com/BolinoIR/harkmcp/releases/latest/download/termux-install.sh | bash
set -euo pipefail
PREFIX="${PREFIX:-/data/data/com.termux/files/usr}"
URL=https://github.com/BolinoIR/harkmcp/releases/latest/download/harkmcp-android-arm64.tar.gz
echo "Downloading harkmcp…"
curl -fsSL "$URL" | tar -xz -C "$PREFIX/bin" harkmcp
chmod +x "$PREFIX/bin/harkmcp"
harkmcp version
cat <<'TXT'

harkmcp is installed. Next:
  harkmcp ngrok <your-ngrok-authtoken> [your-domain]   # once, for a stable public URL
  harkmcp run                                          # start the server (keep Termux open)
  harkmcp connect                                      # prints the URL and token to add in Hark
Screenshots and mouse/keyboard control are not available on Android; files, commands and chat work.
TXT
