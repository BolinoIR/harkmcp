"""harkmcp command line.

  harkmcp                    run the server + a Cloudflare quick tunnel, print URL and token
  harkmcp --no-tunnel        local only (use your own tunnel / Tailscale / port forward)
  harkmcp --tunnel-name NAME run a named Cloudflare tunnel you set up once (fixed URL)
  harkmcp token              show the token
  harkmcp rotate-token       issue a new token (Hark must be updated with it)
  harkmcp config             show settings and where they live
"""
from __future__ import annotations

import argparse
import sys

import uvicorn

from . import __version__
from .auth import BearerAuth
import json
import os
import time

from .bridge import Bridge
from .config import AUDIT_PATH, CONFIG_PATH, STATUS_PATH, Config, new_token
from .server import build_server

BANNER = """
==================================================================
  harkmcp {ver} is running
------------------------------------------------------------------
  MCP URL : {url}
  Token   : {token}
------------------------------------------------------------------
  In Hark, say:  "Add my harkmcp server at {url}"
  and paste the token into the secure key form when it asks.
  Keep this window open. Ctrl+C stops it. Audit log: {audit}
==================================================================
"""


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="harkmcp", description="Let Hark reach this computer over MCP.")
    ap.add_argument("command", nargs="?", default="run", choices=["run", "token", "rotate-token", "config"])
    ap.add_argument("--port", type=int)
    ap.add_argument("--host", help="bind address (default 127.0.0.1; the tunnel connects locally)")
    ap.add_argument("--no-tunnel", action="store_true", help="don't start a Cloudflare tunnel")
    ap.add_argument("--tunnel-name", help="run this named Cloudflare tunnel instead of a quick one")
    ap.add_argument("--public-url", help="the https URL of your own tunnel, just for the banner")
    ap.add_argument("--read-only", action="store_true", help="no writes, commands, or mouse/keyboard")
    ap.add_argument("--root", action="append", help="only allow file access under this folder (repeatable)")
    ap.add_argument("--no-shell", action="store_true")
    ap.add_argument("--no-input", action="store_true", help="disable mouse and keyboard control")
    ap.add_argument("--no-screenshots", action="store_true")
    ap.add_argument("--version", action="version", version=f"harkmcp {__version__}")
    a = ap.parse_args(argv)

    cfg = Config.load()
    if a.command == "token":
        print(cfg.token)
        return 0
    if a.command == "rotate-token":
        cfg.token = new_token()
        cfg.save()
        print(cfg.token)
        print("New token saved. Update it in Hark (the old one stops working now).", file=sys.stderr)
        return 0
    if a.command == "config":
        print(f"config: {CONFIG_PATH}\naudit:  {AUDIT_PATH}")
        print({k: ("***" if k == "token" else v) for k, v in vars(cfg).items()})
        return 0

    # One-run overrides (not saved).
    if a.port: cfg.port = a.port
    if a.host: cfg.host = a.host
    if a.read_only: cfg.read_only = True
    if a.root: cfg.allowed_roots = a.root
    if a.no_shell: cfg.allow_shell = False
    if a.no_input: cfg.allow_input_control = False
    if a.no_screenshots: cfg.allow_screenshots = False

    bridge = Bridge()
    mcp = build_server(cfg, bridge)
    app = BearerAuth(mcp.streamable_http_app(), cfg.token)

    tunnel = None
    url = f"http://{cfg.host}:{cfg.port}/mcp"
    if a.public_url:
        url = a.public_url.rstrip("/") + "/mcp"
    elif a.tunnel_name:
        from .tunnel import start_named_tunnel
        tunnel = start_named_tunnel(a.tunnel_name)
        url = f"(your named tunnel's hostname)/mcp"
    elif not a.no_tunnel:
        from .tunnel import start_quick_tunnel
        try:
            tunnel, public = start_quick_tunnel(cfg.port)
            url = public + "/mcp"
        except Exception as e:  # keep serving locally even if the tunnel fails
            print(f"[harkmcp] tunnel failed: {e}\n[harkmcp] serving locally only.", file=sys.stderr)

    STATUS_PATH.write_text(json.dumps({"url": url, "port": cfg.port, "pid": os.getpid(),
                                       "started": time.time(), "version": __version__}), encoding="utf-8")
    if not url.startswith("http://127"):
        bridge.add("system", f"Server started. Hark connects at {url}", url=url)
    print(BANNER.format(ver=__version__, url=url, token=cfg.token, audit=AUDIT_PATH), flush=True)
    try:
        uvicorn.run(app, host=cfg.host, port=cfg.port, log_level="warning")
    finally:
        if tunnel:
            tunnel.terminate()
        try:
            STATUS_PATH.unlink()
        except OSError:
            pass
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
