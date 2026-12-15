#!/usr/bin/env python3
import base64
import json
import sys
import urllib.error
import urllib.request

BASE = sys.argv[1].rstrip("/")
TOKEN = sys.argv[2]


def http_req(path, method="GET", headers=None, body=None):
    req = urllib.request.Request(BASE + path, data=body, method=method)
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            return resp.status, dict(resp.headers), resp.read()
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read()


def mcp_call(req_id, method, params=None):
    payload = {"jsonrpc": "2.0", "id": req_id, "method": method}
    if params is not None:
        payload["params"] = params
    status, headers, raw = http_req(
        "/mcp",
        method="POST",
        headers={
            "Authorization": f"Bearer {TOKEN}",
            "Content-Type": "application/json",
            "Accept": "application/json, text/event-stream",
        },
        body=json.dumps(payload).encode(),
    )
    assert status == 200, f"{method} returned HTTP {status}: {raw.decode(errors='replace')}"
    text = raw.decode("utf-8", errors="replace").strip()
    if text.startswith("event:") or "\ndata:" in text or text.startswith("data:"):
        for line in text.splitlines():
            if line.startswith("data:"):
                data_str = line[5:].strip()
                if data_str:
                    return json.loads(data_str)
    return json.loads(text)


print("1. Health check...")
st, _, body = http_req("/health")
assert st == 200, f"health failed: {st}"
print("   OK:", body.decode())

print("2. Unauthenticated /mcp check (expects 401 + OAuth discovery header)...")
st, hdrs, _ = http_req("/mcp", method="POST", headers={"Content-Type": "application/json"}, body=b"{}")
assert st == 401, f"expected 401, got {st}"
www_auth = hdrs.get("Www-Authenticate") or hdrs.get("WWW-Authenticate") or ""
assert "resource_metadata=" in www_auth, f"missing resource_metadata in {www_auth}"
print("   OK: 401 with", www_auth)

print("3. OAuth 2.1 metadata endpoints...")
st, _, b1 = http_req("/.well-known/oauth-protected-resource")
assert st == 200
st, _, b2 = http_req("/.well-known/oauth-authorization-server")
assert st == 200
print("   OK:", json.loads(b2)["authorization_endpoint"])

print("4. MCP initialize...")
init = mcp_call(1, "initialize", {
    "protocolVersion": "2025-06-18",
    "capabilities": {},
    "clientInfo": {"name": "verify-script", "version": "1.0"},
})
print("   OK:", init["result"]["serverInfo"])

print("5. MCP tools/list...")
tools = mcp_call(2, "tools/list", {})
names = [t["name"] for t in tools["result"]["tools"]]
print(f"   OK ({len(names)} tools):", ", ".join(names))

print("6. MCP tools/call -> get_tv_state...")
state = mcp_call(3, "tools/call", {"name": "get_tv_state", "arguments": {}})
print("   OK:", state["result"]["content"][0]["text"].replace("\n", " "))

print("7. MCP tools/call -> list_inputs...")
inputs = mcp_call(4, "tools/call", {"name": "list_inputs", "arguments": {}})
print("   OK:", inputs["result"]["content"][0]["text"][:220].replace("\n", " "), "...")

print("8. MCP tools/call -> take_screenshot...")
shot = mcp_call(5, "tools/call", {"name": "take_screenshot", "arguments": {"max_width": 1280}})
img_block = shot["result"]["content"][0]
assert img_block["type"] == "image" and img_block["mimeType"] == "image/jpeg"
img_bytes = base64.b64decode(img_block["data"])
assert img_bytes[:2] == b"\xff\xd8", "not a valid JPEG"
print(f"   OK: valid JPEG ({len(img_bytes)} bytes) —", shot["result"]["content"][1]["text"])

print("9. MCP tools/call -> show_toast...")
toast = mcp_call(6, "tools/call", {"name": "show_toast", "arguments": {"message": "webOS MCP Server is LIVE!"}})
assert not toast["result"].get("isError"), f"toast error: {toast}"
print("   OK: toast sent to TV screen!")

print("\nALL CHECKS PASSED!")
