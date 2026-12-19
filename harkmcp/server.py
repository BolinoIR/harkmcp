"""The MCP tools Hark gets on this computer."""
from __future__ import annotations

import base64
import datetime as dt
import fnmatch
import functools
import getpass
import io
import json
import os
import platform
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
import webbrowser
from pathlib import Path
from typing import Any, Literal

import anyio
from mcp.server.fastmcp import FastMCP, Image
from mcp.server.transport_security import TransportSecuritySettings

from . import __version__
from .bridge import Bridge
from .config import AUDIT_PATH, Config

IS_WIN = platform.system() == "Windows"
IS_MAC = platform.system() == "Darwin"

INSTRUCTIONS = """\
This server is the user's own computer, reached remotely. You can run shell
commands, read and write files, take screenshots, read the clipboard, manage
processes and drive the mouse and keyboard. Call system_info first to learn the
OS, user, home folder and whether VS Code is connected.

When VS Code is connected, the user watches a "Hark" chat panel there: every
command you run shows up in a visible Hark terminal and in the chat, and
send_message posts to that chat. Use send_message to tell the user what you are
doing or to ask them something, then wait_for_reply for their answer. Check
get_user_messages now and then: they may have written to you.

Prefer reading over changing; confirm with the user before deleting files,
killing processes, or anything hard to undo. To operate a GUI: screenshot ->
decide -> mouse_click/type_text -> screenshot to verify.
"""

# Tools that are themselves chat traffic, or too chatty to log as activity.
QUIET_TOOLS = {"send_message", "get_user_messages", "wait_for_reply", "run_command", "run_script",
               "system_info", "screen_size", "vscode_state"}


class PolicyError(Exception):
    pass


def build_server(cfg: Config, bridge: Bridge | None = None) -> FastMCP:
    bridge = bridge or Bridge()
    mcp = FastMCP(
        "harkmcp",
        instructions=INSTRUCTIONS,
        host=cfg.host,
        port=cfg.port,
        stateless_http=True,
        log_level="WARNING",
        json_response=True,
        # The bearer token protects the endpoint; the tunnel rewrites Host.
        transport_security=TransportSecuritySettings(enable_dns_rebinding_protection=False),
    )

    # ---------- helpers ----------
    roots = [Path(r).expanduser().resolve() for r in cfg.allowed_roots]

    def audit(name: str, args: dict[str, Any], status: str) -> None:
        try:
            line = json.dumps({
                "t": dt.datetime.now().isoformat(timespec="seconds"),
                "tool": name, "status": status,
                "args": {k: (str(v)[:200]) for k, v in args.items()},
            })
            with open(AUDIT_PATH, "a", encoding="utf-8") as f:
                f.write(line + "\n")
        except OSError:
            pass

    def guard(kind: str) -> None:
        if kind == "write" and cfg.read_only:
            raise PolicyError("Server is in read-only mode.")
        if kind == "shell" and (cfg.read_only or not cfg.allow_shell):
            raise PolicyError("Shell commands are disabled on this computer.")
        if kind == "input" and (cfg.read_only or not cfg.allow_input_control):
            raise PolicyError("Mouse and keyboard control is disabled on this computer.")
        if kind == "screen" and not cfg.allow_screenshots:
            raise PolicyError("Screenshots are disabled on this computer.")

    def P(path: str) -> Path:
        p = Path(os.path.expandvars(path)).expanduser()
        if not p.is_absolute():
            p = Path.home() / p
        p = p.resolve()
        if roots and not any(p == r or r in p.parents for r in roots):
            raise PolicyError(f"{p} is outside the allowed folders: {', '.join(map(str, roots))}")
        return p

    def clip(text: str, limit: int | None = None) -> str:
        limit = limit or cfg.max_output_chars
        if len(text) <= limit:
            return text
        return text[:limit] + f"\n... [truncated {len(text) - limit} chars]"

    def _describe(name: str, args: dict[str, Any]) -> str:
        main = next((str(args[k]) for k in ("path", "source", "url", "root", "title_contains", "text", "keys", "pid")
                     if k in args), "")
        if name in ("type_text", "clipboard_set"):
            main = f"{len(str(args.get('text', '')))} characters"
        if name in ("mouse_click", "mouse_move"):
            main = f"({args.get('x')}, {args.get('y')})"
        return f"{name.replace('_', ' ')} {main[:160]}".strip()

    def tool(kind: str = "read"):
        """Register a tool: policy check, audit log, and run blocking work off the event loop."""
        def deco(fn):
            @functools.wraps(fn)
            async def wrapper(*args, **kwargs):
                try:
                    guard(kind)
                    result = await anyio.to_thread.run_sync(functools.partial(fn, *args, **kwargs))
                    audit(fn.__name__, kwargs, "ok")
                    if fn.__name__ not in QUIET_TOOLS:
                        bridge.add("activity", _describe(fn.__name__, kwargs), tool=fn.__name__, ok=True)
                    return result
                except Exception as e:
                    audit(fn.__name__, kwargs, f"error: {e}")
                    if fn.__name__ not in QUIET_TOOLS or isinstance(e, PolicyError):
                        bridge.add("activity", f"{_describe(fn.__name__, kwargs)} failed: {e}",
                                   tool=fn.__name__, ok=False)
                    raise
            mcp.tool()(wrapper)
            return fn
        return deco

    # ---------- system ----------
    @tool()
    def system_info() -> dict:
        """OS, machine, user, home folder, uptime, CPU, memory, disks and this server's settings."""
        import psutil
        vm = psutil.virtual_memory()
        disks = []
        for part in psutil.disk_partitions(all=False):
            try:
                u = psutil.disk_usage(part.mountpoint)
                disks.append({"mount": part.mountpoint, "total_gb": round(u.total / 1e9, 1),
                              "free_gb": round(u.free / 1e9, 1)})
            except OSError:
                continue
        battery = psutil.sensors_battery() if hasattr(psutil, "sensors_battery") else None
        return {
            "harkmcp_version": __version__,
            "os": f"{platform.system()} {platform.release()} ({platform.version()})",
            "machine": platform.machine(), "hostname": socket.gethostname(),
            "user": getpass.getuser(), "home": str(Path.home()), "cwd": os.getcwd(),
            "python": sys.version.split()[0],
            "boot_time": dt.datetime.fromtimestamp(psutil.boot_time()).isoformat(timespec="seconds"),
            "local_time": dt.datetime.now().astimezone().isoformat(timespec="seconds"),
            "cpu_count": psutil.cpu_count(), "cpu_percent": psutil.cpu_percent(interval=0.3),
            "memory_gb": {"total": round(vm.total / 1e9, 1), "available": round(vm.available / 1e9, 1)},
            "disks": disks,
            "battery": None if not battery else {"percent": battery.percent, "plugged_in": battery.power_plugged},
            "vscode": {"connected": bridge.extension_connected, **bridge.ext_info},
            "policy": {"read_only": cfg.read_only, "allowed_roots": [str(r) for r in roots] or "all",
                       "shell": cfg.allow_shell, "input_control": cfg.allow_input_control,
                       "screenshots": cfg.allow_screenshots},
        }

    # ---------- shell ----------
    def _shell_argv(command: str, shell: str) -> list[str]:
        if shell == "auto":
            shell = "powershell" if IS_WIN else "bash"
        if shell == "powershell":
            exe = shutil.which("pwsh") or shutil.which("powershell") or "powershell"
            return [exe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", command]
        if shell == "cmd":
            return ["cmd.exe", "/d", "/s", "/c", command]
        if shell == "bash":
            return [shutil.which("bash") or "/bin/sh", "-lc", command]
        if shell == "sh":
            return ["/bin/sh", "-c", command]
        raise ValueError(f"unknown shell {shell}")

    def _run(argv: list[str], cwd: str | None, timeout: int, stdin: str | None,
             on_output=None) -> dict:
        """Run headless. on_output(text_so_far) is called about once a second while it runs,
        so the VS Code chat can show output live."""
        start = time.time()
        proc = subprocess.Popen(
            argv, cwd=str(P(cwd)) if cwd else str(Path.home()),
            stdin=subprocess.PIPE if stdin is not None else subprocess.DEVNULL,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            creationflags=subprocess.CREATE_NO_WINDOW if IS_WIN else 0,
        )
        out_chunks: list[bytes] = []
        err_chunks: list[bytes] = []
        both: list[bytes] = []
        lock = threading.Lock()

        def pump(stream, sink):
            for chunk in iter(lambda: stream.read1(4096) if hasattr(stream, "read1") else stream.read(4096), b""):
                with lock:
                    sink.append(chunk)
                    both.append(chunk)
            stream.close()

        threads = [threading.Thread(target=pump, args=(proc.stdout, out_chunks), daemon=True),
                   threading.Thread(target=pump, args=(proc.stderr, err_chunks), daemon=True)]
        for t in threads:
            t.start()
        if stdin is not None:
            try:
                proc.stdin.write(stdin.encode("utf-8"))
                proc.stdin.close()
            except OSError:
                pass
        timed_out = False
        shown = 0
        while True:
            try:
                proc.wait(timeout=1)
                break
            except subprocess.TimeoutExpired:
                if time.time() - start > timeout:
                    timed_out = True
                    proc.kill()
                    proc.wait()
                    break
                if on_output:
                    with lock:
                        n = len(both)
                        text = b"".join(both).decode("utf-8", errors="replace") if n != shown else None
                    if text is not None:
                        shown = n
                        on_output(text[-20000:])
        for t in threads:
            t.join(timeout=2)
        dec = lambda parts: b"".join(parts).decode("utf-8", errors="replace")
        res = {"exit_code": None if timed_out else proc.returncode, "stdout": clip(dec(out_chunks)),
               "stderr": clip(dec(err_chunks), 20_000), "seconds": round(time.time() - start, 2)}
        if timed_out:
            res["timed_out"] = True
        return res

    def _run_logged(display: str, argv: list[str] | None, command: str | None, shell: str,
                    cwd: str | None, timeout: int, stdin: str | None, where: str) -> dict:
        """Run a command, showing it in the VS Code Hark terminal when VS Code is connected."""
        # Headless by default. "terminal" also shows it in a VS Code terminal, when VS Code is connected
        # (or when the user turned on harkmcp.showTerminal).
        wants_terminal = where == "terminal" or (where == "auto" and bridge.ext_info.get("show_terminal"))
        use_vscode = bool(wants_terminal and bridge.extension_connected and command and stdin is None)
        if bridge.extension_connected and bridge.ext_info.get("confirm_commands") and not use_vscode:
            ok = bridge.ask_extension("confirm", {"command": display, "cwd": cwd or str(Path.home())}, timeout=300)
            if not ok.get("approved"):
                bridge.add("command", display, status="declined", cwd=cwd or str(Path.home()), where="background")
                raise PolicyError("The user declined to run this command.")
        ev = bridge.add("command", display, status="running", cwd=cwd or str(Path.home()),
                        where="vscode" if use_vscode else "background")
        try:
            if use_vscode:
                res = bridge.ask_extension("terminal", {"command": command, "shell": shell,
                                                        "cwd": str(P(cwd)) if cwd else str(Path.home()),
                                                        "timeout": timeout, "event_id": ev["id"]},
                                           timeout=timeout + 30)
                if res.get("denied"):
                    raise PolicyError("The user declined to run this command in VS Code.")
                res = {"exit_code": res.get("exit_code"), "stdout": clip(res.get("output", "")),
                       "timed_out": res.get("timed_out", False), "seconds": res.get("seconds"),
                       "ran_in": "vscode terminal"}
            else:
                res = _run(argv or _shell_argv(command or "", shell), cwd, timeout, stdin,
                           on_output=lambda text: bridge.update(ev["id"], persist=False, output=text))
                res["ran_in"] = "background"
        except Exception as e:
            bridge.update(ev["id"], status="error", output=str(e))
            raise
        out = res.get("stdout", "") + (("\n" + res["stderr"]) if res.get("stderr") else "")
        bridge.update(ev["id"], status="timeout" if res.get("timed_out") else "done",
                      exit_code=res.get("exit_code"), output=out[-20000:], seconds=res.get("seconds"))
        return res

    @tool("shell")
    def run_command(command: str, shell: Literal["auto", "powershell", "cmd", "bash", "sh"] = "auto",
                    cwd: str | None = None, timeout: int = 120, stdin: str | None = None,
                    where: Literal["auto", "background", "terminal"] = "auto") -> dict:
        """Run a shell command and wait for it. shell=auto is PowerShell on Windows, bash elsewhere.
        cwd defaults to the home folder. It runs headless; the command and its live output appear in
        the user's VS Code Hark chat. where="terminal" also shows it in a VS Code terminal.
        Returns exit_code, stdout and stderr."""
        return _run_logged(command, None, command, shell, cwd, max(1, min(timeout, 3600)), stdin, where)

    @tool("shell")
    def run_script(code: str, language: Literal["python", "powershell", "bash", "cmd", "node"] = "python",
                   cwd: str | None = None, timeout: int = 300) -> dict:
        """Write a multi-line script to a temp file and run it. Good for anything longer than one line."""
        ext = {"python": ".py", "powershell": ".ps1", "bash": ".sh", "cmd": ".bat", "node": ".js"}[language]
        with tempfile.NamedTemporaryFile("w", suffix=ext, delete=False, encoding="utf-8") as f:
            f.write(code)
            path = f.name
        try:
            argv = {
                # In the bundled exe sys.executable is harkmcp itself, so use the system Python.
                "python": [(shutil.which("python") or shutil.which("py") or shutil.which("python3") or "python")
                           if getattr(sys, "frozen", False) else sys.executable, path],
                "powershell": _shell_argv("", "powershell")[:-1] + ["-File", path],
                "bash": [shutil.which("bash") or "/bin/sh", path],
                "cmd": ["cmd.exe", "/d", "/c", path],
                "node": [shutil.which("node") or "node", path],
            }[language]
            first = code.strip().splitlines()[0] if code.strip() else ""
            label = f"[{language} script, {len(code.splitlines())} lines] {first[:120]}"
            return _run_logged(label, argv, None, "auto", cwd, max(1, min(timeout, 3600)), None, "background")
        finally:
            try:
                os.unlink(path)
            except OSError:
                pass

    @tool("shell")
    def start_process(command: str, cwd: str | None = None) -> dict:
        """Launch a program in the background without waiting (an app, a long job). Returns its pid."""
        kw: dict[str, Any] = {"cwd": str(P(cwd)) if cwd else str(Path.home()),
                              "stdout": subprocess.DEVNULL, "stderr": subprocess.DEVNULL}
        if IS_WIN:
            kw["creationflags"] = subprocess.DETACHED_PROCESS | subprocess.CREATE_NEW_PROCESS_GROUP
            proc = subprocess.Popen(command, shell=True, **kw)
        else:
            proc = subprocess.Popen(command, shell=True, start_new_session=True, **kw)
        return {"pid": proc.pid, "started": command}

    # ---------- files ----------
    @tool()
    def list_dir(path: str = "~", show_hidden: bool = False, limit: int = 500) -> dict:
        """List a folder: name, type, size and modified time of each entry."""
        p = P(path)
        entries = []
        for e in sorted(p.iterdir(), key=lambda x: (not x.is_dir(), x.name.lower())):
            if not show_hidden and e.name.startswith("."):
                continue
            try:
                st = e.stat()
                entries.append({"name": e.name, "type": "dir" if e.is_dir() else "file",
                                "size": st.st_size if e.is_file() else None,
                                "modified": dt.datetime.fromtimestamp(st.st_mtime).isoformat(timespec="seconds")})
            except OSError:
                entries.append({"name": e.name, "type": "unreadable"})
            if len(entries) >= limit:
                break
        return {"path": str(p), "count": len(entries), "entries": entries}

    @tool()
    def file_info(path: str) -> dict:
        """Size, type, timestamps of a file or folder, and whether it exists."""
        p = P(path)
        if not p.exists():
            return {"path": str(p), "exists": False}
        st = p.stat()
        f = lambda t: dt.datetime.fromtimestamp(t).isoformat(timespec="seconds")
        return {"path": str(p), "exists": True, "type": "dir" if p.is_dir() else "file", "size": st.st_size,
                "created": f(st.st_ctime), "modified": f(st.st_mtime), "accessed": f(st.st_atime)}

    @tool()
    def read_file(path: str, offset: int = 0, limit: int = 2000, encoding: str = "utf-8") -> dict:
        """Read a text file by lines (offset = first line, 0-based; limit = number of lines)."""
        p = P(path)
        with open(p, "r", encoding=encoding, errors="replace") as fh:
            lines = fh.readlines()
        chunk = lines[offset: offset + limit]
        return {"path": str(p), "total_lines": len(lines), "offset": offset,
                "content": clip("".join(chunk)), "more": offset + limit < len(lines)}

    @tool()
    def read_file_base64(path: str, max_bytes: int = 10_000_000) -> dict:
        """Read any file (binary too) as base64, up to max_bytes. Use to pull files off the computer."""
        p = P(path)
        size = p.stat().st_size
        if size > max_bytes:
            raise ValueError(f"File is {size} bytes, over max_bytes={max_bytes}")
        return {"path": str(p), "size": size, "base64": base64.b64encode(p.read_bytes()).decode()}

    @tool("write")
    def write_file(path: str, content: str, append: bool = False, encoding: str = "utf-8",
                   make_dirs: bool = True) -> dict:
        """Create or overwrite a text file (append=True adds to the end)."""
        p = P(path)
        if make_dirs:
            p.parent.mkdir(parents=True, exist_ok=True)
        with open(p, "a" if append else "w", encoding=encoding, newline="") as fh:
            fh.write(content)
        return {"path": str(p), "bytes": p.stat().st_size}

    @tool("write")
    def write_file_base64(path: str, base64_data: str, make_dirs: bool = True) -> dict:
        """Write binary data (base64) to a file. Use to push files onto the computer."""
        p = P(path)
        if make_dirs:
            p.parent.mkdir(parents=True, exist_ok=True)
        p.write_bytes(base64.b64decode(base64_data))
        return {"path": str(p), "bytes": p.stat().st_size}

    @tool("write")
    def edit_file(path: str, old_text: str, new_text: str, replace_all: bool = False) -> dict:
        """Replace exact text in a file. old_text must match once unless replace_all is set."""
        p = P(path)
        text = p.read_text(encoding="utf-8")
        n = text.count(old_text)
        if n == 0:
            raise ValueError("old_text not found")
        if n > 1 and not replace_all:
            raise ValueError(f"old_text matches {n} times; pass more context or replace_all=True")
        p.write_text(text.replace(old_text, new_text) if replace_all else text.replace(old_text, new_text, 1),
                     encoding="utf-8")
        return {"path": str(p), "replacements": n if replace_all else 1}

    @tool("write")
    def make_dir(path: str) -> dict:
        """Create a folder (and any missing parents)."""
        p = P(path)
        p.mkdir(parents=True, exist_ok=True)
        return {"path": str(p), "created": True}

    @tool("write")
    def move_path(source: str, destination: str, overwrite: bool = False) -> dict:
        """Move or rename a file or folder."""
        s, d = P(source), P(destination)
        if d.exists() and not overwrite:
            raise FileExistsError(f"{d} exists; pass overwrite=True")
        return {"moved_to": shutil.move(str(s), str(d))}

    @tool("write")
    def copy_path(source: str, destination: str, overwrite: bool = False) -> dict:
        """Copy a file or a whole folder."""
        s, d = P(source), P(destination)
        if d.exists() and not overwrite:
            raise FileExistsError(f"{d} exists; pass overwrite=True")
        if s.is_dir():
            shutil.copytree(s, d, dirs_exist_ok=overwrite)
        else:
            d.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(s, d)
        return {"copied_to": str(d)}

    @tool("write")
    def delete_path(path: str, recursive: bool = False, to_trash: bool = True) -> dict:
        """Delete a file or folder. Goes to the Recycle Bin/Trash by default (to_trash=False deletes for good).
        Folders need recursive=True."""
        p = P(path)
        if p.is_dir() and not recursive:
            raise IsADirectoryError("Folder: pass recursive=True to delete it")
        if to_trash:
            from send2trash import send2trash
            send2trash(str(p))
            return {"trashed": str(p)}
        shutil.rmtree(p) if p.is_dir() else p.unlink()
        return {"deleted": str(p)}

    @tool()
    def search_files(root: str = "~", pattern: str = "*", contains: str | None = None,
                     max_results: int = 200, max_depth: int = 8) -> dict:
        """Find files under root whose name matches a glob (e.g. *.pdf), optionally containing some text."""
        base = P(root)
        out: list[str] = []
        base_depth = len(base.parts)
        skip = {"node_modules", ".git", "$Recycle.Bin", "AppData", "__pycache__", ".venv"}
        for dirpath, dirnames, filenames in os.walk(base):
            if len(Path(dirpath).parts) - base_depth >= max_depth:
                dirnames[:] = []
            dirnames[:] = [d for d in dirnames if d not in skip and not d.startswith(".")]
            for name in filenames:
                if not fnmatch.fnmatch(name.lower(), pattern.lower()):
                    continue
                full = os.path.join(dirpath, name)
                if contains is not None:
                    try:
                        if os.path.getsize(full) > 20_000_000:
                            continue
                        with open(full, "r", encoding="utf-8", errors="ignore") as fh:
                            if contains not in fh.read():
                                continue
                    except OSError:
                        continue
                out.append(full)
                if len(out) >= max_results:
                    return {"results": out, "truncated": True}
        return {"results": out, "truncated": False}

    @tool("write")
    def download_url(url: str, destination: str) -> dict:
        """Download a URL straight onto the computer."""
        d = P(destination)
        d.parent.mkdir(parents=True, exist_ok=True)
        req = urllib.request.Request(url, headers={"User-Agent": f"harkmcp/{__version__}"})
        with urllib.request.urlopen(req, timeout=120) as r, open(d, "wb") as fh:
            shutil.copyfileobj(r, fh)
        return {"path": str(d), "bytes": d.stat().st_size}

    # ---------- open things ----------
    @tool("write")
    def open_path(path: str) -> dict:
        """Open a file or folder with its default app (like double-clicking it)."""
        p = P(path)
        if IS_WIN:
            os.startfile(str(p))  # type: ignore[attr-defined]
        else:
            subprocess.Popen(["open" if IS_MAC else "xdg-open", str(p)])
        return {"opened": str(p)}

    @tool("write")
    def open_url(url: str) -> dict:
        """Open a web page in the computer's default browser."""
        webbrowser.open(url)
        return {"opened": url}

    # ---------- screen ----------
    @tool("screen")
    def screenshot(monitor: int = 0, max_width: int = 1600, quality: int = 70) -> Image:
        """Capture the screen. monitor=0 is all monitors together, 1 is the primary, 2 the next.
        Downscaled to max_width; image coordinates are scaled too (see screen_size to map back)."""
        import mss
        from PIL import Image as PILImage
        with mss.mss() as sct:
            mon = sct.monitors[monitor]
            raw = sct.grab(mon)
            img = PILImage.frombytes("RGB", raw.size, raw.bgra, "raw", "BGRX")
        if img.width > max_width:
            img = img.resize((max_width, round(img.height * max_width / img.width)))
        buf = io.BytesIO()
        img.save(buf, format="JPEG", quality=quality)
        return Image(data=buf.getvalue(), format="jpeg")

    @tool()
    def screen_size() -> dict:
        """Monitor layout in real pixels, to map screenshot coordinates to mouse coordinates."""
        import mss
        with mss.mss() as sct:
            return {"monitors": [dict(m) for m in sct.monitors]}

    # ---------- mouse & keyboard ----------
    def _gui():
        import pyautogui
        pyautogui.FAILSAFE = True  # slam the mouse into a corner to abort
        pyautogui.PAUSE = 0.05
        return pyautogui

    @tool("input")
    def mouse_move(x: int, y: int, duration: float = 0.2) -> dict:
        """Move the mouse to screen pixel (x, y) in real (unscaled) coordinates."""
        _gui().moveTo(x, y, duration=duration)
        return {"x": x, "y": y}

    @tool("input")
    def mouse_click(x: int | None = None, y: int | None = None,
                    button: Literal["left", "right", "middle"] = "left", clicks: int = 1) -> dict:
        """Click at (x, y) in real screen coordinates, or where the mouse is if omitted. clicks=2 double-clicks."""
        _gui().click(x=x, y=y, button=button, clicks=clicks, interval=0.08)
        return {"clicked": [x, y], "button": button, "clicks": clicks}

    @tool("input")
    def mouse_drag(x: int, y: int, to_x: int, to_y: int, duration: float = 0.5) -> dict:
        """Press at (x, y), drag to (to_x, to_y), release."""
        g = _gui()
        g.moveTo(x, y)
        g.dragTo(to_x, to_y, duration=duration, button="left")
        return {"from": [x, y], "to": [to_x, to_y]}

    @tool("input")
    def mouse_scroll(amount: int, x: int | None = None, y: int | None = None) -> dict:
        """Scroll the wheel: positive is up, negative is down."""
        _gui().scroll(amount, x=x, y=y)
        return {"scrolled": amount}

    @tool("input")
    def type_text(text: str, interval: float = 0.01) -> dict:
        """Type text into whatever has focus. Non-ASCII text is pasted through the clipboard."""
        g = _gui()
        if text.isascii():
            g.write(text, interval=interval)
        else:
            import pyperclip
            old = pyperclip.paste()
            pyperclip.copy(text)
            g.hotkey("command" if IS_MAC else "ctrl", "v")
            time.sleep(0.2)
            pyperclip.copy(old)
        return {"typed_chars": len(text)}

    @tool("input")
    def press_keys(keys: list[str]) -> dict:
        """Press a key or a combo together, e.g. ["enter"], ["ctrl","c"], ["win","r"], ["alt","tab"]."""
        g = _gui()
        g.hotkey(*keys) if len(keys) > 1 else g.press(keys[0])
        return {"pressed": keys}

    # ---------- windows ----------
    @tool()
    def list_windows() -> dict:
        """Open windows with their titles and positions (Windows only)."""
        if not IS_WIN:
            raise RuntimeError("list_windows works on Windows only; use run_command on other systems")
        import pygetwindow as gw
        return {"windows": [{"title": w.title, "left": w.left, "top": w.top, "width": w.width,
                             "height": w.height, "active": w.isActive, "minimized": w.isMinimized}
                            for w in gw.getAllWindows() if w.title.strip()]}

    @tool("input")
    def focus_window(title_contains: str) -> dict:
        """Bring the first window whose title contains this text to the front (Windows only)."""
        if not IS_WIN:
            raise RuntimeError("focus_window works on Windows only")
        import pygetwindow as gw
        wins = [w for w in gw.getAllWindows() if title_contains.lower() in w.title.lower()]
        if not wins:
            raise LookupError(f"No window title contains {title_contains!r}")
        w = wins[0]
        if w.isMinimized:
            w.restore()
        try:
            w.activate()
        except Exception:
            _gui().press("alt")  # Windows refuses focus steals unless a key was pressed
            w.activate()
        return {"focused": w.title}

    # ---------- clipboard ----------
    @tool()
    def clipboard_get() -> dict:
        """Read the text on the clipboard."""
        import pyperclip
        return {"text": clip(pyperclip.paste())}

    @tool("write")
    def clipboard_set(text: str) -> dict:
        """Put text on the clipboard."""
        import pyperclip
        pyperclip.copy(text)
        return {"chars": len(text)}

    # ---------- processes ----------
    @tool()
    def list_processes(name_contains: str | None = None, sort_by: Literal["memory", "cpu", "name"] = "memory",
                       limit: int = 50) -> dict:
        """Running processes with pid, name, CPU % and memory MB."""
        import psutil
        procs = []
        for p in psutil.process_iter(["pid", "name", "memory_info", "cpu_percent", "username"]):
            info = p.info
            if name_contains and name_contains.lower() not in (info["name"] or "").lower():
                continue
            procs.append({"pid": info["pid"], "name": info["name"], "user": info.get("username"),
                          "cpu": info["cpu_percent"],
                          "memory_mb": round(info["memory_info"].rss / 1e6, 1) if info["memory_info"] else None})
        key = {"memory": lambda x: -(x["memory_mb"] or 0), "cpu": lambda x: -(x["cpu"] or 0),
               "name": lambda x: (x["name"] or "").lower()}[sort_by]
        procs.sort(key=key)
        return {"count": len(procs), "processes": procs[:limit]}

    @tool("write")
    def kill_process(pid: int, force: bool = False) -> dict:
        """End a process by pid (force=True kills it immediately)."""
        import psutil
        p = psutil.Process(pid)
        name = p.name()
        p.kill() if force else p.terminate()
        return {"ended": pid, "name": name}

    # ---------- notify ----------
    @tool()
    def notify(title: str, message: str) -> dict:
        """Show a desktop notification on the computer."""
        if IS_WIN:
            ps = ("[reflection.assembly]::loadwithpartialname('System.Windows.Forms')|Out-Null;"
                  "$n=New-Object System.Windows.Forms.NotifyIcon;$n.Icon=[System.Drawing.SystemIcons]::Information;"
                  "$n.Visible=$true;$n.ShowBalloonTip(8000,$env:T,$env:M,'Info');Start-Sleep 8;$n.Dispose()")
            subprocess.Popen(_shell_argv(ps, "powershell"), env={**os.environ, "T": title, "M": message},
                             creationflags=subprocess.CREATE_NO_WINDOW)
        elif IS_MAC:
            subprocess.run(["osascript", "-e", f"display notification {json.dumps(message)} with title {json.dumps(title)}"])
        else:
            subprocess.run(["notify-send", title, message])
        return {"shown": True}

    # ---------- chat with the user (VS Code Hark panel) ----------
    @tool()
    def send_message(text: str, kind: Literal["info", "question", "success", "warning", "error"] = "info") -> dict:
        """Post a message to the user's Hark chat in VS Code (saved locally). Markdown is supported.
        Use kind=question when you need an answer, then call wait_for_reply."""
        ev = bridge.add("hark", text, kind=kind)
        return {"sent": True, "id": ev["id"], "vscode_connected": bridge.extension_connected}

    @tool()
    def get_user_messages(include_read: bool = False, limit: int = 20) -> dict:
        """Messages the user typed in the VS Code Hark chat that you have not read yet
        (include_read=True returns the recent ones regardless)."""
        if include_read:
            msgs = [e for e in bridge.events if e["role"] == "user"][-limit:]
            bridge.unread_replies()
        else:
            msgs = bridge.unread_replies()[-limit:]
        return {"messages": [{"text": m["text"], "time": m["t"]} for m in msgs],
                "vscode_connected": bridge.extension_connected}

    @tool()
    def wait_for_reply(timeout: int = 50) -> dict:
        """Wait up to timeout seconds (max 280) for the user to write in the VS Code Hark chat."""
        msgs = bridge.wait_for_reply(max(1, min(timeout, 280)))
        return {"replied": bool(msgs), "messages": [{"text": m["text"], "time": m["t"]} for m in msgs]}

    @tool()
    def get_conversation(limit: int = 50) -> dict:
        """The saved chat so far (messages, commands and their results), newest last."""
        evs = bridge.events[-limit:]
        return {"events": [{k: v for k, v in e.items() if k in ("t", "role", "text", "kind", "status",
                                                                "exit_code")} for e in evs]}

    # ---------- VS Code ----------
    def _vscode(kind: str, payload: dict[str, Any], timeout: float = 20) -> dict:
        if not bridge.extension_connected:
            raise RuntimeError("VS Code with the harkmcp extension is not connected right now")
        return bridge.ask_extension(kind, payload, timeout)

    @tool()
    def vscode_state() -> dict:
        """What the user has open in VS Code: workspace folders, active file, cursor, selection text,
        open tabs, and problem counts."""
        return _vscode("editor_state", {})

    @tool()
    def vscode_diagnostics(path: str | None = None) -> dict:
        """Errors and warnings VS Code shows (for one file, or the whole workspace)."""
        return _vscode("diagnostics", {"path": str(P(path)) if path else None})

    @tool()
    def vscode_open_file(path: str, line: int | None = None, column: int | None = None) -> dict:
        """Open a file in the user's VS Code editor, optionally at a line."""
        return _vscode("open_file", {"path": str(P(path)), "line": line, "column": column})

    @tool("write")
    def vscode_show_diff(path: str, new_content: str, title: str | None = None) -> dict:
        """Show the user a side-by-side diff of a proposed change to a file in VS Code
        and let them Accept or Reject it. Returns {"accepted": bool}. Waits up to 10 minutes."""
        return _vscode("show_diff", {"path": str(P(path)), "new_content": new_content, "title": title},
                       timeout=600)

    # ---------- health ----------
    @mcp.custom_route("/health", methods=["GET"])
    async def health(request):  # noqa: ARG001
        from starlette.responses import JSONResponse
        return JSONResponse({"ok": True, "name": "harkmcp", "version": __version__})

    bridge.routes(mcp, cfg.bridge_key)
    return mcp
