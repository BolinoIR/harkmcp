"""Local bridge between the MCP server and the VS Code extension.

The extension talks to these /bridge/* routes on 127.0.0.1 with the bridge key from
~/.harkmcp/config.json. Hark's messages, the user's replies and every tool call are
saved as a conversation in ~/.harkmcp/conversations/, so the chat survives restarts
and VS Code can show it at any time.
"""
from __future__ import annotations

import datetime as dt
import hmac
import itertools
import json
import threading
import time
import uuid
from pathlib import Path
from typing import Any

import anyio
from starlette.requests import Request
from starlette.responses import JSONResponse

from .config import HOME

CONV_DIR = HOME / "conversations"
CURRENT = CONV_DIR / "current.jsonl"


def _now() -> str:
    return dt.datetime.now().astimezone().isoformat(timespec="seconds")


class Bridge:
    def __init__(self) -> None:
        CONV_DIR.mkdir(parents=True, exist_ok=True)
        self.cond = threading.Condition()
        self.events: list[dict[str, Any]] = []
        self._seq = itertools.count(1)
        self.epoch = uuid.uuid4().hex[:8]  # changes when a new conversation starts
        self._load_current()
        self.read_upto = max((e["seq"] for e in self.events if e["role"] == "user"), default=0)
        # Requests waiting for the extension (run in terminal, editor state, ...).
        self.requests: list[dict[str, Any]] = []
        self.results: dict[str, dict[str, Any]] = {}
        self.ext_last_seen = 0.0
        self.ext_info: dict[str, Any] = {}

    # ---------- conversation ----------
    def _load_current(self) -> None:
        if CURRENT.exists():
            for line in CURRENT.read_text(encoding="utf-8").splitlines():
                try:
                    self.events.append(json.loads(line))
                except json.JSONDecodeError:
                    continue
        last = max((max(e.get("seq", 0), e.get("seq_updated", 0)) for e in self.events), default=0)
        self._seq = itertools.count(last + 1)

    def add(self, role: str, text: str, **meta: Any) -> dict[str, Any]:
        """role: hark | user | command | activity | system"""
        with self.cond:
            ev = {"seq": next(self._seq), "id": uuid.uuid4().hex[:12], "t": _now(),
                  "role": role, "text": text, **meta}
            self.events.append(ev)
            with open(CURRENT, "a", encoding="utf-8") as f:
                f.write(json.dumps(ev, ensure_ascii=False) + "\n")
            self.cond.notify_all()
            return ev

    def update(self, ev_id: str, persist: bool = True, **changes: Any) -> None:
        """Change an event already shown (live output, a command that finished).
        persist=False only tells VS Code; the file is rewritten when the command ends."""
        with self.cond:
            for ev in self.events:
                if ev["id"] == ev_id:
                    ev.update(changes)
                    ev["seq_updated"] = next(self._seq)
            if persist:
                self._rewrite()
            self.cond.notify_all()

    def _rewrite(self) -> None:
        tmp = CURRENT.with_suffix(".tmp")
        tmp.write_text("".join(json.dumps(e, ensure_ascii=False) + "\n" for e in self.events), encoding="utf-8")
        tmp.replace(CURRENT)

    def new_conversation(self) -> str:
        with self.cond:
            archived = ""
            if self.events:
                first = self.events[0]["t"][:19].replace(":", "-")
                archived = f"{first}.jsonl"
                CURRENT.replace(CONV_DIR / archived)
            self.events = []
            self._seq = itertools.count(1)
            self.read_upto = 0
            self.epoch = uuid.uuid4().hex[:8]
            self.cond.notify_all()
            return archived

    def list_conversations(self) -> list[dict[str, Any]]:
        out = []
        for p in sorted(CONV_DIR.glob("*.jsonl"), reverse=True):
            if p.name == CURRENT.name:
                continue
            first = ""
            try:
                for line in p.open(encoding="utf-8"):
                    ev = json.loads(line)
                    if ev["role"] in ("hark", "user"):
                        first = ev["text"][:80]
                        break
            except (OSError, json.JSONDecodeError):
                pass
            out.append({"name": p.name, "preview": first})
        return out

    def changes_since(self, cursor: int) -> list[dict[str, Any]]:
        return [e for e in self.events if max(e["seq"], e.get("seq_updated", 0)) > cursor]

    def cursor(self) -> int:
        return max((max(e["seq"], e.get("seq_updated", 0)) for e in self.events), default=0)

    # ---------- replies ----------
    def unread_replies(self, mark_read: bool = True) -> list[dict[str, Any]]:
        with self.cond:
            new = [e for e in self.events if e["role"] == "user" and e["seq"] > self.read_upto]
            if new and mark_read:
                self.read_upto = new[-1]["seq"]
            return new

    def wait_for_reply(self, timeout: float) -> list[dict[str, Any]]:
        end = time.time() + timeout
        with self.cond:
            while True:
                new = self.unread_replies()
                if new:
                    return new
                left = end - time.time()
                if left <= 0:
                    return []
                self.cond.wait(left)

    # ---------- extension requests ----------
    @property
    def extension_connected(self) -> bool:
        return time.time() - self.ext_last_seen < 40

    def ask_extension(self, kind: str, payload: dict[str, Any], timeout: float) -> dict[str, Any]:
        """Queue a request for VS Code and block until it answers."""
        req_id = uuid.uuid4().hex[:12]
        with self.cond:
            self.requests.append({"id": req_id, "kind": kind, **payload})
            self.cond.notify_all()
            end = time.time() + timeout
            while req_id not in self.results:
                left = end - time.time()
                if left <= 0:
                    self.requests = [r for r in self.requests if r["id"] != req_id]
                    raise TimeoutError(f"VS Code did not answer the {kind} request in {timeout:.0f}s")
                self.cond.wait(left)
            return self.results.pop(req_id)

    # ---------- HTTP routes (127.0.0.1, bridge key) ----------
    def routes(self, mcp, bridge_key: str) -> None:
        expected = bridge_key.encode()

        def ok(request: Request) -> bool:
            # cloudflared also connects from 127.0.0.1, so anything carrying a
            # Cloudflare header came from the internet and is refused.
            if any(h.startswith("cf-") for h in request.headers.keys()):
                return False
            got = request.headers.get("x-harkmcp-bridge", "").encode()
            return hmac.compare_digest(got, expected)

        deny = lambda: JSONResponse({"error": "forbidden"}, status_code=403)

        @mcp.custom_route("/bridge/hello", methods=["POST"])
        async def hello(request: Request):
            if not ok(request):
                return deny()
            self.ext_info = await request.json()
            self.ext_last_seen = time.time()
            return JSONResponse({"ok": True, "cursor": self.cursor(), "epoch": self.epoch})

        @mcp.custom_route("/bridge/events", methods=["GET"])
        async def events(request: Request):
            """Long-poll: events changed after ?after=cursor in conversation ?epoch= (25 s max).
            A different epoch means a new conversation started: everything is sent with reset=true."""
            if not ok(request):
                return deny()
            self.ext_last_seen = time.time()
            after = int(request.query_params.get("after", "0"))
            epoch = request.query_params.get("epoch", "")

            def wait() -> dict[str, Any]:
                with self.cond:
                    if epoch != self.epoch:
                        return {"events": list(self.events), "reset": True}
                    self.cond.wait_for(lambda: epoch != self.epoch or bool(self.changes_since(after)), timeout=25)
                    if epoch != self.epoch:
                        return {"events": list(self.events), "reset": True}
                    return {"events": self.changes_since(after), "reset": False}

            out = await anyio.to_thread.run_sync(wait)
            return JSONResponse({**out, "cursor": self.cursor(), "epoch": self.epoch,
                                 "unread_by_hark": sum(1 for e in self.events if e["role"] == "user" and e["seq"] > self.read_upto)})

        @mcp.custom_route("/bridge/conversation", methods=["GET"])
        async def conversation(request: Request):
            if not ok(request):
                return deny()
            name = request.query_params.get("name")
            if not name or name == "current":
                return JSONResponse({"name": "current", "events": self.events, "cursor": self.cursor()})
            p = (CONV_DIR / Path(name).name)
            evs = [json.loads(l) for l in p.read_text(encoding="utf-8").splitlines() if l.strip()] if p.exists() else []
            return JSONResponse({"name": p.name, "events": evs})

        @mcp.custom_route("/bridge/conversations", methods=["GET"])
        async def conversations(request: Request):
            if not ok(request):
                return deny()
            return JSONResponse({"conversations": self.list_conversations()})

        @mcp.custom_route("/bridge/new", methods=["POST"])
        async def new(request: Request):
            if not ok(request):
                return deny()
            return JSONResponse({"archived": self.new_conversation()})

        @mcp.custom_route("/bridge/reply", methods=["POST"])
        async def reply(request: Request):
            if not ok(request):
                return deny()
            body = await request.json()
            text = (body.get("text") or "").strip()
            if not text:
                return JSONResponse({"error": "empty"}, status_code=400)
            ev = self.add("user", text)
            return JSONResponse({"ok": True, "event": ev})

        @mcp.custom_route("/bridge/requests", methods=["GET"])
        async def requests_(request: Request):
            """Long-poll for work Hark wants VS Code to do."""
            if not ok(request):
                return deny()
            self.ext_last_seen = time.time()

            def wait() -> list[dict[str, Any]]:
                with self.cond:
                    self.cond.wait_for(lambda: bool(self.requests), timeout=25)
                    taken, self.requests = self.requests, []
                    return taken

            return JSONResponse({"requests": await anyio.to_thread.run_sync(wait)})

        @mcp.custom_route("/bridge/result", methods=["POST"])
        async def result(request: Request):
            if not ok(request):
                return deny()
            body = await request.json()
            with self.cond:
                self.results[body["id"]] = body.get("result") or {}
                self.cond.notify_all()
            return JSONResponse({"ok": True})
