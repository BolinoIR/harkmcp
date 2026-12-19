# harkmcp

**Let [Hark](https://hark.com) reach your Windows PC remotely — and watch everything it does in a VS Code chat.**

`harkmcp.exe` is a small, headless MCP server (one Go binary, nothing to install). It opens a Cloudflare tunnel with `cloudflared`, so Hark can call it from anywhere with a bearer token. The VS Code extension starts it, and shows Hark's messages and every command it runs as a live, saved conversation you can reply in.

```
 Hark ──HTTPS──▶ Cloudflare ──▶ cloudflared.exe ──▶ harkmcp.exe :8765 ◀── local bridge ──▶ VS Code: Hark chat
                                (supervised:          │ 42 MCP tools                          messages, live command
                                 auto-restart)        │ ~/.harkmcp/conversations              output, replies, screenshots
```

## Install

1. Download **`harkmcp-win32-x64.vsix`** from the [latest release](https://github.com/BolinoIR/harkmcp/releases/latest). It contains `harkmcp.exe` and `cloudflared.exe`.
2. VS Code → Extensions → `…` → **Install from VSIX…** (or `code --install-extension harkmcp-win32-x64.vsix`).
3. Click the **Hark** icon in the activity bar. The server starts in the background and the tunnel comes up within a few seconds.
4. In the chat, **Copy message** and paste it to Hark, then **Copy token** and paste it into the secure form Hark shows you.

harkmcp keeps running when you close VS Code, so Hark can still reach the PC. Stop it from the Hark menu (`…` → Stop server), or with `harkmcp stop`.

## The chat

- **Hark's messages** with Markdown; questions are highlighted, and the composer lights up while Hark waits for your answer.
- **Commands** appear the moment they start, stream their output live, and finish with exit code and duration. Click a card to expand or collapse it; copy output with one click.
- **Screenshots** Hark takes appear inline (click to enlarge).
- **Other actions** (files read or written, clicks, keys) collapse into a compact timeline.
- **Your replies** are marked *Read* once Hark has read them.
- **History**: the clock button lists earlier conversations; **+** starts a new one. Everything is stored in `~/.harkmcp/conversations/`.
- **Address changed?** A quick tunnel gets a new URL after a restart. The chat shows a banner with **Copy for Hark** so you can give Hark the new one.

## The tunnel

`cloudflared.exe` runs under a supervisor inside harkmcp:

- If it exits or loses its connection, it is restarted (with back-off) and the new URL is posted in the chat.
- If it can't connect within 45 s, the next attempt switches between `--protocol auto` (QUIC) and `http2`, for networks that block UDP.
- Its output goes to `~/.harkmcp/server.log`.

For an address that never changes, use a named tunnel on your own domain: `cloudflared tunnel login`, `cloudflared tunnel create harkmcp`, `cloudflared tunnel route dns harkmcp hark.example.com`, then set `harkmcp.tunnel` = `cloudflare-named`, `harkmcp.tunnelName` = `harkmcp`, `harkmcp.publicUrl` = `https://hark.example.com`.

## Tools Hark gets (42)

| Area | Tools |
|---|---|
| Chat | `send_message`, `get_user_messages`, `wait_for_reply`, `get_conversation` |
| Shell | `run_command` (PowerShell by default; cmd, pwsh, bash), `run_script` (python, powershell, cmd, bash, node), `start_process` |
| Files | `list_dir`, `file_info`, `read_file`, `read_file_base64`, `write_file`, `write_file_base64`, `edit_file`, `make_dir`, `copy_path`, `move_path`, `delete_path` (Recycle Bin), `search_files`, `download_url` |
| Screen & input | `screenshot` (whole desktop, a monitor, or one window), `screen_info`, `mouse_move`, `mouse_click`, `mouse_drag`, `mouse_scroll`, `type_text` (any language), `press_keys`, `list_windows`, `focus_window` |
| VS Code | `vscode_state`, `vscode_diagnostics`, `vscode_open_file`, `vscode_show_diff` (you Accept or Reject, and can edit first) |
| System | `system_info`, `list_processes`, `kill_process`, `clipboard_get`, `clipboard_set`, `open_path`, `open_url`, `notify` |

Mouse coordinates are in the pixels of the last screenshot, so Hark can click what it sees. The process is per-monitor DPI aware, so scaled displays line up.

## Security

- Every MCP request needs `Authorization: Bearer <token>` (256-bit random, in `~/.harkmcp/config.json`); without it: `401`.
- harkmcp listens on `127.0.0.1` only. The internet reaches it only through the tunnel.
- The VS Code bridge (`/bridge/*`) uses a separate key, accepts loopback only, and refuses anything that came through Cloudflare.
- Every tool call is logged to `~/.harkmcp/audit.log` and shown in the chat.
- Settings: `harkmcp.confirmCommands` (approve each command), `harkmcp.readOnly`, `harkmcp.allowedFolders`, `harkmcp.allowInputControl`, `harkmcp.allowScreenshots`. **Issue a New Token** in the menu revokes the old one.

Anyone with the URL **and** the token can control the PC. Treat the token like a password.

## Without VS Code

`harkmcp-windows-x64.zip` has `harkmcp.exe` and `cloudflared.exe`:

```
harkmcp                     start the server + tunnel, print the URL and token
harkmcp status | connect    state, or the URL and token to give Hark
harkmcp stop
harkmcp autostart on|off    start with Windows
harkmcp rotate-token
harkmcp run --help          --no-tunnel, --public-url, --read-only, --root DIR, --no-input, ...
```

## Build

Needs Go 1.24+ and Node 20+, on any OS (Go cross-compiles the Windows exe):

```
bash packaging/build.sh       # dist/harkmcp.exe, dist/harkmcp-win32-x64.vsix, dist/harkmcp-windows-x64.zip
cd server && go build -o /tmp/harkmcp . && cd .. && HARKMCP_BIN=/tmp/harkmcp python tests/smoke_test.py
```

`server/` is the Go server, `vscode/` the extension (TypeScript, no runtime dependencies).

## License

MIT
