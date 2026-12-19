"""End-to-end check: start harkmcp, act as Hark (MCP client) and as VS Code (bridge client).

    python tests/smoke_test.py
"""
import asyncio
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

import httpx
from mcp import ClientSession
from mcp.client.streamable_http import streamablehttp_client

PORT = 8790
BASE = f"http://127.0.0.1:{PORT}"
home = tempfile.mkdtemp(prefix="harkmcp-test-")
env = {**os.environ, "HARKMCP_HOME": home, "NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost"}
server = subprocess.Popen([sys.executable, "-m", "harkmcp", "--no-tunnel", "--port", str(PORT)], env=env,
                          cwd=Path(__file__).resolve().parent.parent)
os.environ.update({"NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost"})


def wait_up():
    for _ in range(60):
        try:
            if httpx.get(BASE + "/health", timeout=1).status_code == 200:
                return
        except httpx.HTTPError:
            pass
        time.sleep(0.5)
    raise SystemExit("server did not start")


def fake_vscode(key):
    h = {"x-harkmcp-bridge": key}
    c = httpx.Client(timeout=40)
    c.post(BASE + "/bridge/hello", json={"vscode": "test"}, headers=h)
    for _ in range(4):
        for q in c.get(BASE + "/bridge/requests", headers=h).json()["requests"]:
            res = ({"exit_code": 0, "output": "vscode ran it\n", "seconds": 0.1} if q["kind"] == "terminal"
                   else {"workspace_folders": ["/proj"]})
            c.post(BASE + "/bridge/result", json={"id": q["id"], "result": res}, headers=h)


async def main():
    wait_up()
    cfg = json.loads(Path(home, "config.json").read_text())
    assert httpx.post(BASE + "/mcp").status_code == 401, "MCP must need the token"
    assert httpx.get(BASE + "/bridge/conversations").status_code == 403, "bridge must need its key"
    assert httpx.get(BASE + "/bridge/conversations", headers={"x-harkmcp-bridge": cfg["bridge_key"],
                                                               "cf-connecting-ip": "1.1.1.1"}).status_code == 403

    async with streamablehttp_client(BASE + "/mcp", headers={"Authorization": "Bearer " + cfg["token"]}) as (r, w, _):
        async with ClientSession(r, w) as s:
            await s.initialize()
            names = {t.name for t in (await s.list_tools()).tools}
            for need in ("run_command", "send_message", "wait_for_reply", "read_file", "screenshot", "vscode_state"):
                assert need in names, need

            async def call(name, args):
                res = await s.call_tool(name, args)
                assert not res.isError, (name, res.content)
                return json.loads(res.content[0].text)

            assert (await call("run_command", {"command": "echo hi"}))["stdout"].strip() == "hi"
            f = Path(home, "x.txt")
            await call("write_file", {"path": str(f), "content": "one\ntwo\n"})
            await call("edit_file", {"path": str(f), "old_text": "two", "new_text": "three"})
            assert "three" in (await call("read_file", {"path": str(f)}))["content"]

            threading.Thread(target=fake_vscode, args=(cfg["bridge_key"],), daemon=True).start()
            time.sleep(1)
            await call("send_message", {"text": "hello **you**"})
            assert (await call("run_command", {"command": "echo x"}))["ran_in"] == "background"
            assert (await call("run_command", {"command": "echo x", "where": "terminal"}))["ran_in"] == "vscode terminal"
            slow = "import time\nfor i in range(3):\n    print(i, flush=True)\n    time.sleep(1)\n"
            assert (await call("run_script", {"code": slow}))["stdout"].split() == ["0", "1", "2"]
            assert (await call("vscode_state", {}))["workspace_folders"] == ["/proj"]

            threading.Timer(1, lambda: httpx.post(BASE + "/bridge/reply", json={"text": "ok!"},
                                                  headers={"x-harkmcp-bridge": cfg["bridge_key"]})).start()
            got = await call("wait_for_reply", {"timeout": 10})
            assert got["replied"] and got["messages"][0]["text"] == "ok!"

    ev = httpx.get(BASE + "/bridge/events?after=0&epoch=", headers={"x-harkmcp-bridge": cfg["bridge_key"]}, timeout=30).json()
    roles = [e["role"] for e in ev["events"]]
    assert "hark" in roles and "user" in roles and "command" in roles, roles
    print("smoke test passed:", len(names), "tools,", len(roles), "chat events")


try:
    asyncio.run(main())
finally:
    server.terminate()
