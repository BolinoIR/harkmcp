"""Cloudflare quick tunnel: gives the local server a public HTTPS URL, no account needed."""
from __future__ import annotations

import platform
import re
import shutil
import subprocess
import sys
import threading
import urllib.request
from pathlib import Path

from .config import BIN_DIR

RELEASE = "https://github.com/cloudflare/cloudflared/releases/latest/download/"
URL_RE = re.compile(r"https://[a-z0-9-]+\.trycloudflare\.com")


def _asset() -> str:
    system, machine = platform.system(), platform.machine().lower()
    arch = "arm64" if machine in ("arm64", "aarch64") else "amd64"
    if system == "Windows":
        return f"cloudflared-windows-{arch}.exe"
    if system == "Linux":
        return f"cloudflared-linux-{arch}"
    raise RuntimeError("On macOS install cloudflared with:  brew install cloudflared")


def find_cloudflared() -> str:
    found = shutil.which("cloudflared")
    if found:
        return found
    BIN_DIR.mkdir(parents=True, exist_ok=True)
    asset = _asset()
    target = BIN_DIR / ("cloudflared.exe" if asset.endswith(".exe") else "cloudflared")
    if not target.exists():
        print(f"[harkmcp] downloading {asset} ...", file=sys.stderr)
        urllib.request.urlretrieve(RELEASE + asset, target)
        target.chmod(0o755)
    return str(target)


def start_quick_tunnel(port: int, timeout: float = 60) -> tuple[subprocess.Popen, str]:
    exe = find_cloudflared()
    proc = subprocess.Popen(
        [exe, "tunnel", "--no-autoupdate", "--url", f"http://127.0.0.1:{port}"],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, bufsize=1,
    )
    found: dict[str, str] = {}
    ready = threading.Event()

    def pump() -> None:
        for line in proc.stdout:  # type: ignore[union-attr]
            m = URL_RE.search(line)
            if m and not ready.is_set():
                found["url"] = m.group(0)
                ready.set()

    threading.Thread(target=pump, daemon=True).start()
    if not ready.wait(timeout):
        proc.terminate()
        raise RuntimeError("cloudflared did not report a public URL in time")
    return proc, found["url"]


def start_named_tunnel(name: str) -> subprocess.Popen:
    """For a fixed hostname you set up once with `cloudflared tunnel create`."""
    return subprocess.Popen([find_cloudflared(), "tunnel", "--no-autoupdate", "run", name])
