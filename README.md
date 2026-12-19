# harkmcp

**An MCP server that lets [Hark](https://hark.com) reach your computer remotely, with a VS Code extension that shows everything Hark does as a saved chat.**

Hark sends commands and messages through MCP. The server runs headless: the VS Code extension starts the bundled `harkmcp` executable, and every command Hark runs appears in the **Hark chat** the moment it starts, then updates with its output as it runs and its exit code when it ends. Hark's messages and your replies sit in the same conversation, saved locally so you can scroll back through it and answer.

```
 Hark ──HTTPS──▶ Cloudflare tunnel ──▶ harkmcp.exe (127.0.0.1:8765) ◀──local bridge──▶ VS Code extension
                                          │  MCP tools: shell, files,           │  Hark chat panel (saved):
                                          │  screen, mouse/keyboard, …          │  messages, commands + live output
                                          └─ ~/.harkmcp/conversations/*.jsonl   └─ editor state, diffs, problems
```

## Install (Windows)

1. Get `harkmcp-win32-x64.vsix` from the [Releases page](https://github.com/BolinoIR/harkmcp/releases). It carries its own Python runtime, so nothing else needs installing.
2. Install it: VS Code → Extensions → `…` → **Install from VSIX…**, or
   ```
   code --install-extension harkmcp-win32-x64.vsix
   ```
3. VS Code starts the server and a free Cloudflare tunnel (cloudflared downloads itself the first time). The **Hark** icon appears in the activity bar and `Hark` in the status bar.

On macOS or Linux, `pip install .` and VS Code finds `harkmcp` on your PATH.

## Connect Hark (once)

1. Run **Hark: Copy Connection Details** → *Copy message for Hark*.
2. Paste it to Hark. Hark registers the server and shows you a secure form for the token.
3. Run the command again → *Copy token only*, and paste it into that form (never into the chat).

That's it. Hark can now call the tools below, and everything it does shows up in the Hark chat.

> **The quick tunnel's URL changes every time the server restarts.** For a fixed address, create a named Cloudflare tunnel once
> (`cloudflared tunnel login`, `cloudflared tunnel create harkmcp`, `cloudflared tunnel route dns harkmcp hark.yourdomain.com`,
> with its ingress pointing at `http://127.0.0.1:8765`), then set `harkmcp.tunnel` = `cloudflare-named`,
> `harkmcp.tunnelName` = `harkmcp`, `harkmcp.publicUrl` = `https://hark.yourdomain.com`.
> Tailscale Funnel or ngrok work too: set `harkmcp.tunnel` = `none` and `harkmcp.publicUrl`.

## The chat

- **Hark's messages** (`send_message`) appear as bubbles, with Markdown. Questions are marked.
- **Commands** appear as cards the moment Hark runs them (`running`), fill in with output live, and finish with the exit code and time.
  They run headless; turn on `harkmcp.showTerminal` to also watch them in a VS Code terminal (Ctrl+C there stops one).
- **Your replies** go back to Hark: it reads them with `get_user_messages`, or waits with `wait_for_reply`.
- **Saved locally** in `~/.harkmcp/conversations/`. **New Conversation** (`+` in the panel) archives the current one; pick older ones from the dropdown.
- A notification pops when Hark writes and the panel is hidden.

## Tools Hark gets

| Area | Tools |
|---|---|
| Chat | `send_message`, `get_user_messages`, `wait_for_reply`, `get_conversation` |
| Shell | `run_command` (headless, shown live in the chat), `run_script` (python / powershell / bash / cmd / node), `start_process` |
| Files | `list_dir`, `file_info`, `read_file`, `read_file_base64`, `write_file`, `write_file_base64`, `edit_file`, `make_dir`, `copy_path`, `move_path`, `delete_path` (Recycle Bin by default), `search_files`, `download_url` |
| VS Code | `vscode_state` (open folder, active file, selection, tabs, problems), `vscode_diagnostics`, `vscode_open_file`, `vscode_show_diff` (you Accept or Reject) |
| Screen & input | `screenshot`, `screen_size`, `mouse_move`, `mouse_click`, `mouse_drag`, `mouse_scroll`, `type_text`, `press_keys`, `list_windows`, `focus_window` |
| System | `system_info`, `list_processes`, `kill_process`, `clipboard_get`, `clipboard_set`, `open_path`, `open_url`, `notify` |

## Security

- Hark must send `Authorization: Bearer <token>`; without it every MCP request gets `401`. The token is a 256-bit random value in `~/.harkmcp/config.json`. **Hark: Issue a New Token** replaces it.
- The server listens on `127.0.0.1` only; the internet reaches it only through your tunnel.
- The VS Code bridge (`/bridge/*`) uses a separate local key and refuses anything that came through Cloudflare.
- Every tool call is logged to `~/.harkmcp/audit.log` and shown in the chat.
- Settings to narrow what Hark can do: `harkmcp.confirmCommands` (ask before each command), `harkmcp.readOnly`, `harkmcp.allowedFolders`, `harkmcp.allowInputControl`, `harkmcp.allowScreenshots`.
- Moving the mouse into a screen corner aborts mouse/keyboard control (PyAutoGUI fail-safe).

Anyone with the URL **and** the token can control this computer. Treat the token like a password.

## Settings

| Setting | Default | |
|---|---|---|
| `harkmcp.autoStart` | `true` | Start the server with VS Code |
| `harkmcp.tunnel` | `cloudflare-quick` | `cloudflare-quick`, `cloudflare-named`, or `none` |
| `harkmcp.tunnelName` / `harkmcp.publicUrl` | | For a fixed URL |
| `harkmcp.port` | `8765` | Local port |
| `harkmcp.serverPath` | | Use your own `harkmcp` build |
| `harkmcp.confirmCommands` | `false` | Ask before each command |
| `harkmcp.showTerminal` | `false` | Also show commands in a VS Code terminal |
| `harkmcp.readOnly` | `false` | Look, don't touch |
| `harkmcp.allowedFolders` | `[]` | Limit file access |
| `harkmcp.allowInputControl` / `harkmcp.allowScreenshots` | `true` | |
| `harkmcp.notifyOnMessage` | `true` | Pop-up when Hark writes |

## Without VS Code

`harkmcp-win32-x64-portable.zip` runs on its own: unzip it anywhere and run `harkmcp.cmd` (server + quick tunnel; prints the URL and token).
The conversation is still saved and shows up when you open VS Code.

```
harkmcp.cmd                 # server + quick tunnel
harkmcp.cmd --help          # --no-tunnel, --read-only, --root DIR, --no-input, ...
harkmcp.cmd token           # show the token
```

From source on any OS: `pip install .` then `harkmcp`.

## Build

No Windows machine or GitHub Actions needed. On Linux or macOS:

```
bash packaging/build_windows.sh     # dist/harkmcp-win32-x64.vsix + dist/harkmcp-win32-x64-portable.zip
python tests/smoke_test.py          # end-to-end test (Hark side + VS Code side)
```

It bundles the official Windows embeddable Python with Windows wheels resolved by `uv`.
To publish, create a release on GitHub and drag the two files from `dist/` onto it.
(`packaging/build_exe.py` makes a single-file PyInstaller build instead, on the OS you run it on.)

## License

MIT
