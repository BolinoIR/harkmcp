"""End-to-end test of harkmcp: act as Hark (MCP client) and as VS Code (bridge client).

    cd server && go build -o /tmp/harkmcp . && cd ..
    pip install mcp httpx
    HARKMCP_BIN=/tmp/harkmcp python tests/smoke_test.py            # local only
    HARKMCP_BIN=/tmp/harkmcp TUNNEL=1 python tests/smoke_test.py   # also through a real Cloudflare tunnel
"""
import asyncio
import base64, json
import os
import subprocess
import tempfile
import threading
import time
from pathlib import Path

import httpx
from mcp import ClientSession
from mcp.client.streamable_http import streamablehttp_client

BIN = os.environ.get("HARKMCP_BIN", "harkmcp")
PORT = 8790
BASE = f"http://127.0.0.1:{PORT}"
TUNNEL = os.environ.get("TUNNEL") == "1"
home = tempfile.mkdtemp(prefix="harkmcp-test-")
os.environ.update({"NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost"})
args = [BIN, "run", "--port", str(PORT), "--background"] + ([] if TUNNEL else ["--no-tunnel"])
server = subprocess.Popen(args, env={**os.environ, "HARKMCP_HOME": home})


def status(key):
    return httpx.get(BASE + "/bridge/status", headers={"x-harkmcp-bridge": key}, timeout=2).json()


def wait_up():
    for _ in range(100):
        try:
            if httpx.get(BASE + "/health", timeout=1).status_code == 200:
                return
        except httpx.HTTPError:
            pass
        time.sleep(0.2)
    raise SystemExit("server did not start")


def fake_vscode(key):
    h = {"x-harkmcp-bridge": key}
    c = httpx.Client(timeout=40)
    c.post(BASE + "/bridge/hello", json={"vscode": "test", "workspace": ["/proj"]}, headers=h)
    for _ in range(3):
        for q in c.get(BASE + "/bridge/requests", headers=h).json()["requests"]:
            c.post(BASE + "/bridge/result", json={"id": q["id"], "result": {"workspace_folders": ["/proj"]}}, headers=h)


async def main():
    wait_up()
    cfg = json.loads(Path(home, "config.json").read_text())
    key = cfg["bridge_key"]
    url = BASE + "/mcp"
    if TUNNEL:
        for _ in range(120):
            st = status(key)
            if st["tunnel"] == "online":
                url = st["url"]
                break
            time.sleep(0.5)
        else:
            raise SystemExit(f"tunnel never came online: {status(key)}")
        print("tunnel:", url)
        for _ in range(30):  # a new trycloudflare hostname takes a few seconds to resolve
            try:
                if httpx.post(url, timeout=10).status_code == 401:
                    break
            except httpx.HTTPError:
                pass
            time.sleep(2)
        time.sleep(15)  # some proxies refuse a brand-new hostname for a little longer

    assert httpx.post(url).status_code == 401, "MCP must need the token"
    assert httpx.get(BASE + "/bridge/status").status_code == 403, "bridge must need its key"
    assert httpx.get(BASE + "/bridge/status", headers={"x-harkmcp-bridge": key, "cf-connecting-ip": "1.1.1.1"}).status_code == 403

    async with streamablehttp_client(url, headers={"Authorization": "Bearer " + cfg["token"]}) as (r, w, _):
        async with ClientSession(r, w) as s:
            info = await s.initialize()
            names = {t.name for t in (await s.list_tools()).tools}
            for need in ("run_command", "send_message", "wait_for_reply", "read_file", "screenshot", "vscode_state", "mouse_click"):
                assert need in names, need

            async def call(name, a):
                res = await s.call_tool(name, a)
                assert not res.isError, (name, res.content)
                return json.loads(res.content[0].text)

            out = await call("run_command", {"command": "echo hi; sleep 1; echo bye"})
            assert out["exit_code"] == 0 and out["output"].split() == ["hi", "bye"], out
            assert (await call("run_command", {"command": "exit 3"}))["exit_code"] == 3
            f = Path(home, "x.txt")
            await call("write_file", {"path": str(f), "content": "one\ntwo\n"})
            await call("edit_file", {"path": str(f), "old_text": "two", "new_text": "three"})
            assert "three" in (await call("read_file", {"path": str(f)}))["content"]
            assert str(f) in (await call("search_files", {"root": home, "pattern": "*.txt"}))["results"]

            threading.Thread(target=fake_vscode, args=(key,), daemon=True).start()
            time.sleep(1)
            await call("send_message", {"text": "hello **you**", "kind": "question"})
            assert (await call("vscode_state", {}))["workspace_folders"] == ["/proj"]
            threading.Timer(1, lambda: httpx.post(BASE + "/bridge/reply", json={"text": "ok!"},
                                                  headers={"x-harkmcp-bridge": key})).start()
            got = await call("wait_for_reply", {"timeout_seconds": 10})
            assert got["replied"] and got["messages"][0]["text"] == "ok!"

            # attachments: a file from disk + a pasted PNG
            png = base64.b64encode(bytes.fromhex("89504e470d0a1a0a0000000d4948445200000001000000010806000000"
                                                 "1f15c4890000000d49444154789c6360000002000154a24f5d0000000049454e44ae426082")).decode()
            r = httpx.post(BASE + "/bridge/reply", headers={"x-harkmcp-bridge": key}, timeout=30, json={
                "text": "see these", "files": [{"name": "x.txt", "path": str(f)},
                                               {"name": "shot.png", "data": "data:image/png;base64," + png}]})
            assert r.status_code == 200, r.text
            got = await call("get_user_messages", {})
            atts = got["messages"][-1]["attachments"]
            assert [a["name"] for a in atts] == ["x.txt", "shot.png"], atts
            txt = await call("get_attachment", {"id": atts[0]["id"]})
            assert "three" in txt["text"], txt
            img = await s.call_tool("get_attachment", {"id": atts[1]["id"]})
            assert not img.isError and img.content[0].type == "image", img.content
            bad = httpx.post(BASE + "/bridge/reply", headers={"x-harkmcp-bridge": key}, json={"files": [{"name": "d", "path": home}]})
            assert bad.status_code == 400, bad.text

    ev = httpx.get(BASE + "/bridge/events?after=0&epoch=", headers={"x-harkmcp-bridge": key}, timeout=30).json()
    roles = [e["role"] for e in ev["events"]]
    assert {"hark", "user", "command", "activity"} <= set(roles), roles
    cmd = next(e for e in ev["events"] if e["role"] == "command")
    assert cmd["status"] == "done" and "bye" in cmd["output"]
    print(f"smoke test passed: {info.serverInfo.name} {info.serverInfo.version}, {len(names)} tools, {len(roles)} chat events")


try:
    asyncio.run(main())
finally:
    server.terminate()
