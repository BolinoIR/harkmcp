# Changelog

## 0.2.0
- Real `harkmcp.exe` (Go, single file) replaces the bundled Python runtime; `cloudflared.exe` ships with it.
- Supervised tunnel: auto-restart, HTTP/2 fallback when QUIC is blocked, new URL posted in the chat.
- Server keeps running after VS Code closes; `harkmcp stop`, `autostart on|off`.
- Redesigned chat: live command cards, inline screenshots, activity timeline, read receipts, "Hark is waiting" state, history, setup steps, address-changed banner.
- Native Windows mouse/keyboard (SendInput, Unicode typing), window capture, DPI awareness, Recycle Bin deletes.

## 0.1.0
- First release.
