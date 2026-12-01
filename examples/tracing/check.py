"""End to end tracing check, run in a container on the compose network (see README.md).

1. Calls get_city_state and sell_resource through /mcp with a W3C traceparent, so the gateway
   joins a trace id chosen here.
2. Calls sell_resource through the dev API with a secret-looking argument (refused as
   invalid_arguments), in a second chosen trace.
3. Reads both traces back from Jaeger's HTTP API, prints their spans, and fails if a span is
   missing, if the traces are not the ones sent, or if the secret appears anywhere in the
   service's traces.
"""

import json
import os
import secrets
import sys
import time
import urllib.error
import urllib.request

GATEWAY = os.environ.get("GATEWAY_URL", "http://gateway:8080")
JAEGER = os.environ.get("JAEGER_URL", "http://jaeger:16686")
SERVICE = os.environ.get("SERVICE", "gamewarden")
SECRET = "sk_live_E2E" + secrets.token_hex(6)


def post(url, body, headers):
    req = urllib.request.Request(url, data=json.dumps(body).encode(), method="POST", headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status, r.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()


def get_json(url):
    with urllib.request.urlopen(url, timeout=10) as r:
        return json.load(r)


def traceparent(tid):
    return "00-" + tid + "-" + secrets.token_hex(8) + "-01"


def mcp_call(tid, n, tool, args):
    status, text = post(GATEWAY + "/mcp", {
        "jsonrpc": "2.0", "id": n, "method": "tools/call", "params": {"name": tool, "arguments": args},
    }, {
        "Content-Type": "application/json", "Accept": "application/json, text/event-stream",
        "Mcp-Protocol-Version": "2025-06-18", "X-Dev-Player": "tracer-1", "traceparent": traceparent(tid),
    })
    print(f"MCP {tool}: HTTP {status} {text[:160]}")
    if status != 200:
        sys.exit("MCP call failed")


def wait_trace(tid):
    for _ in range(40):
        try:
            data = get_json(f"{JAEGER}/api/traces/{tid}").get("data") or []
            if data and len(data[0]["spans"]) > 0:
                time.sleep(2)  # let late spans of the same trace arrive
                return get_json(f"{JAEGER}/api/traces/{tid}")["data"][0]
        except urllib.error.HTTPError:
            pass
        time.sleep(1)
    sys.exit(f"trace {tid} never reached Jaeger")


def show(trace):
    spans = trace["spans"]
    by_id = {s["spanID"]: s for s in spans}

    def depth(s):
        d = 0
        while True:
            parents = [r["spanID"] for r in s.get("references", []) if r["refType"] == "CHILD_OF"]
            if not parents or parents[0] not in by_id:
                return d
            s, d = by_id[parents[0]], d + 1

    for s in sorted(spans, key=lambda s: s["startTime"]):
        tags = {t["key"]: t["value"] for t in s["tags"]}
        keep = {k: v for k, v in tags.items() if k.startswith(("gamewarden.", "http.", "url.", "otel.status")) or k == "error"}
        print("  " * depth(s) + f"- {s['operationName']}  {json.dumps(keep, sort_keys=True)}")
    return [s["operationName"] for s in spans]


def main():
    t1, t2 = secrets.token_hex(16), secrets.token_hex(16)
    mcp_call(t1, 1, "get_city_state", {})
    mcp_call(t1, 2, "sell_resource", {"resource": "food", "quantity": 1})
    status, text = post(GATEWAY + "/v1/tools/sell_resource/call", {"arguments": {"resource": SECRET, "quantity": 1}}, {
        "Content-Type": "application/json", "X-Dev-Player": "tracer-1", "traceparent": traceparent(t2),
    })
    print(f"dev API sell_resource with a secret argument: HTTP {status} {text[:120]}")

    print(f"\nTrace {t1} (two MCP calls):")
    names1 = show(wait_trace(t1))
    print(f"spans: {len(names1)}")
    print(f"\nTrace {t2} (dev API, invalid arguments):")
    names2 = show(wait_trace(t2))
    print(f"spans: {len(names2)}")

    want = ["POST /mcp", "gamewarden.call", "gamewarden.admit", "gamewarden.validate", "gamewarden.reserve",
            "gamewarden.backend", "GET", "POST", "gamewarden.settle", "gamewarden.audit"]
    missing = [w for w in want if w not in names1]
    if missing:
        sys.exit(f"missing spans in trace 1: {missing}")
    if "POST /v1/tools/{name}/call" not in names2 or "gamewarden.backend" in names2:
        sys.exit(f"unexpected spans in trace 2: {names2}")

    everything = json.dumps(get_json(f"{JAEGER}/api/traces?service={SERVICE}&limit=200&lookback=1h"))
    if SECRET in everything:
        sys.exit("the secret argument reached Jaeger")
    print(f"\nservices: {get_json(JAEGER + '/api/services')['data']}")
    print(f"secret argument {SECRET} found in Jaeger: no")
    print("OK")


if __name__ == "__main__":
    main()
