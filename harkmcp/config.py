"""Settings stored in ~/.harkmcp/config.json (token, policy)."""
from __future__ import annotations

import json
import os
import secrets
from dataclasses import asdict, dataclass, field
from pathlib import Path

HOME = Path(os.environ.get("HARKMCP_HOME", Path.home() / ".harkmcp"))
CONFIG_PATH = HOME / "config.json"
AUDIT_PATH = HOME / "audit.log"
BIN_DIR = HOME / "bin"
STATUS_PATH = HOME / "status.json"  # url/port/pid of the running server, read by VS Code


@dataclass
class Config:
    token: str = ""        # what Hark sends (Authorization: Bearer ...)
    bridge_key: str = ""   # what the VS Code extension sends, local only
    host: str = "127.0.0.1"
    port: int = 8765
    # Empty list means every path is allowed.
    allowed_roots: list[str] = field(default_factory=list)
    read_only: bool = False          # blocks writes, deletes, commands, input control
    allow_shell: bool = True         # run_command / run_script
    allow_input_control: bool = True  # mouse + keyboard
    allow_screenshots: bool = True
    max_output_chars: int = 100_000

    @classmethod
    def load(cls) -> "Config":
        HOME.mkdir(parents=True, exist_ok=True)
        data = {}
        if CONFIG_PATH.exists():
            data = json.loads(CONFIG_PATH.read_text(encoding="utf-8"))
        cfg = cls(**{k: v for k, v in data.items() if k in cls.__dataclass_fields__})
        if not cfg.token or not cfg.bridge_key:
            cfg.token = cfg.token or new_token()
            cfg.bridge_key = cfg.bridge_key or secrets.token_urlsafe(24)
            cfg.save()
        return cfg

    def save(self) -> None:
        HOME.mkdir(parents=True, exist_ok=True)
        CONFIG_PATH.write_text(json.dumps(asdict(self), indent=2), encoding="utf-8")
        try:
            os.chmod(CONFIG_PATH, 0o600)
        except OSError:
            pass


def new_token() -> str:
    return "hark_" + secrets.token_urlsafe(32)
