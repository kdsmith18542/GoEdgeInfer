#!/usr/bin/env bash
# Cross-platform conformance gate for GoEdgeInfer's pure-Go pivot tools.
# Runs on Linux, macOS and Windows (Git Bash).
#
# Drives the real edgegateway and schemaeval binaries against a deterministic
# mock OpenAI-compatible upstream and records platform-independent results for
# cross-platform comparison. It checks:
#   - edgegateway /healthz, /v1/models passthrough, validated tool execution
#     loop with the allowlisted echo builtin, and /mcp initialize/tools/list
#   - schemaeval native raw validation, repair after a wrong argument, and a
#     rejected response that must exit non-zero
#
# Output:
#   cases.json    platform-independent results used by the cross-verify job
#   summary.json  cases.json plus platform and commit metadata
#
# Environment:
#   GOEDGEINFER_BIN_DIR         directory with edgegateway, schemaeval and goedgeinferctl
#                               (if unset, the binaries are built into a temp directory)
#   GOEDGEINFER_GATE_OUT        output directory (default: artifacts/ci-gate)
#   GOEDGEINFER_GATE_PLATFORM   label (default: uname -s-uname -m)
#   GOEDGEINFER_GATE_EXE_SUFFIX executable suffix (default: empty, or .exe on Windows)
set -euo pipefail

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
# Git Bash on Windows needs POSIX paths for file tests, commands and redirection.
if command -v cygpath >/dev/null 2>&1; then
  if [ -n "${GOEDGEINFER_BIN_DIR:-}" ]; then
    GOEDGEINFER_BIN_DIR=$(cygpath -u "$GOEDGEINFER_BIN_DIR")
  fi
  if [ -n "${GOEDGEINFER_GATE_OUT:-}" ]; then
    GOEDGEINFER_GATE_OUT=$(cygpath -u "$GOEDGEINFER_GATE_OUT")
  fi
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/goedgeinfer-gate.XXXXXX")
mock_pid=""
gateway_pid=""
cleanup() {
  if [ -n "$gateway_pid" ]; then
    kill "$gateway_pid" 2>/dev/null || true
    wait "$gateway_pid" 2>/dev/null || true
  fi
  if [ -n "$mock_pid" ]; then
    kill "$mock_pid" 2>/dev/null || true
    wait "$mock_pid" 2>/dev/null || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT HUP INT TERM

fail() {
  echo "gate: $*" >&2
  exit 1
}

py=python3
if ! command -v "$py" >/dev/null 2>&1; then
  py=python
fi
command -v "$py" >/dev/null 2>&1 || fail "required tool 'python3' or 'python' is not on PATH"

suffix=${GOEDGEINFER_GATE_EXE_SUFFIX:-}
if [ -z "$suffix" ] && [ -f "${GOEDGEINFER_BIN_DIR:-}/edgegateway.exe" ]; then
  suffix=.exe
fi

bin_dir=${GOEDGEINFER_BIN_DIR:-}
if [ -z "$bin_dir" ]; then
  command -v go >/dev/null 2>&1 || fail "required tool 'go' is not on PATH when GOEDGEINFER_BIN_DIR is unset"
  bin_dir="$work/bin"
  mkdir -p "$bin_dir"
  echo "gate: building edgegateway and schemaeval"
  (cd "$root" && CGO_ENABLED=0 go build -trimpath -o "$bin_dir/edgegateway$suffix" ./cmd/edgegateway) || fail "edgegateway build failed"
  (cd "$root" && CGO_ENABLED=0 go build -trimpath -o "$bin_dir/schemaeval$suffix" ./cmd/schemaeval) || fail "schemaeval build failed"
fi

gateway_bin="$bin_dir/edgegateway$suffix"
schemaeval_bin="$bin_dir/schemaeval$suffix"
[ -x "$gateway_bin" ] || fail "missing executable $gateway_bin"
[ -x "$schemaeval_bin" ] || fail "missing executable $schemaeval_bin"

platform=${GOEDGEINFER_GATE_PLATFORM:-$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m)}
out=${GOEDGEINFER_GATE_OUT:-$root/artifacts/ci-gate}
commit=${GITHUB_SHA:-$(git -C "$root" rev-parse --short HEAD 2>/dev/null || echo local)}

rm -rf "$out"
mkdir -p "$out" "$work/cwd" "$work/out"

# Deterministic mock llama-server. The request model selects the scenario:
#   raw-model     valid native tool call
#   repair-model  valid call after one rejected attempt
#   bad-model     plain answer, rejected when a tool call is required
#   qwen3.5-0.8b  edgegateway echo tool loop / MCP passthrough
cat > "$work/mock_server.py" <<'PY'
import json
import sys
import socketserver
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

port_file, log_file = sys.argv[1], sys.argv[2]
requests = []


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def send_json(self, code, payload):
        body = json.dumps(payload).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/v1/models":
            self.send_json(200, {"object": "list", "data": [{"id": "qwen3.5-0.8b", "object": "model"}]})
        else:
            self.send_json(404, {"error": "not found"})

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length)
        try:
            req = json.loads(raw or b"{}")
        except Exception:
            req = {}
        requests.append(req)
        with open(log_file, "w", encoding="utf-8") as f:
            json.dump(requests, f)
        if self.path != "/v1/chat/completions":
            self.send_json(404, {"error": "not found"})
            return

        model = req.get("model", "")
        messages = req.get("messages", [])
        tools = req.get("tools", [])
        names = []
        for tool in tools:
            fn = tool.get("function", {}) if isinstance(tool, dict) else {}
            if isinstance(fn, dict) and fn.get("name"):
                names.append(fn["name"])
        has_tool_result = any(m.get("role") == "tool" for m in messages)
        has_repair = any(
            m.get("role") == "user" and "previous response was not accepted" in (m.get("content") or "")
            for m in messages
        )

        def tool_response(name, args):
            return {
                "id": "chatcmpl-mock",
                "object": "chat.completion",
                "model": model or "mock",
                "choices": [{
                    "index": 0,
                    "message": {
                        "role": "assistant",
                        "content": "",
                        "tool_calls": [{
                            "id": "call_1",
                            "type": "function",
                            "function": {"name": name, "arguments": json.dumps(args, separators=(",", ":"))},
                        }],
                    },
                    "finish_reason": "tool_calls",
                }],
            }

        def text_response(text):
            return {
                "id": "chatcmpl-mock",
                "object": "chat.completion",
                "model": model or "mock",
                "choices": [{
                    "index": 0,
                    "message": {"role": "assistant", "content": text},
                    "finish_reason": "stop",
                }],
            }

        if "echo" in names:
            if has_tool_result:
                self.send_json(200, text_response("the echo tool returned hello"))
            else:
                self.send_json(200, tool_response("echo", {"text": "hello"}))
            return

        if "get_weather" in names:
            if model == "bad-model":
                self.send_json(200, text_response("I cannot help with that."))
            elif model == "repair-model" and not has_repair:
                self.send_json(200, tool_response("get_weather", {"city": "Boston", "unit": "imperial"}))
            else:
                self.send_json(200, tool_response("get_weather", {"city": "Boston", "unit": "metric"}))
            return

        self.send_json(200, text_response("mock answer"))


class LocalServer(ThreadingHTTPServer):
    # HTTPServer.server_bind() calls socket.getfqdn() on the bind address.
    # Reverse DNS for 127.0.0.1 can stall for many seconds on macOS runners, so
    # bind directly and write the port as soon as the socket is listening.
    def server_bind(self):
        socketserver.TCPServer.server_bind(self)
        self.server_name = self.server_address[0]
        self.server_port = self.server_address[1]


server = LocalServer(("127.0.0.1", 0), Handler)
with open(port_file, "w", encoding="utf-8") as f:
    f.write(str(server.server_address[1]))
server.serve_forever()
PY

"$py" "$work/mock_server.py" "$work/mock.port" "$work/mock.requests.json" \
  > "$work/out/mock.log" 2>&1 &
mock_pid=$!
i=0
while [ "$i" -lt 300 ]; do
  [ -s "$work/mock.port" ] && break
  kill -0 "$mock_pid" 2>/dev/null || fail "mock upstream exited during startup: $(cat "$work/out/mock.log")"
  sleep 0.05
  i=$((i + 1))
done
[ -s "$work/mock.port" ] || fail "mock upstream did not write its port: $(cat "$work/out/mock.log")"
mock_port=$(cat "$work/mock.port")
upstream="http://127.0.0.1:$mock_port"

gw_port=$("$py" - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
)

"$gateway_bin" --listen "127.0.0.1:$gw_port" --upstream "$upstream" \
  --model qwen3.5-0.8b --execute-tools --builtin-tools echo --max-tool-rounds 2 \
  > "$work/out/edgegateway.log" 2>&1 &
gateway_pid=$!
i=0
while [ "$i" -lt 300 ]; do
  if "$py" - "$gw_port" <<'PY' >/dev/null 2>&1
import sys
import urllib.request
with urllib.request.urlopen(f"http://127.0.0.1:{sys.argv[1]}/healthz", timeout=1) as r:
    sys.exit(0 if r.status == 200 else 1)
PY
  then
    break
  fi
  kill -0 "$gateway_pid" 2>/dev/null || fail "edgegateway exited during startup: $(cat "$work/out/edgegateway.log")"
  sleep 0.05
  i=$((i + 1))
done
"$py" - "$gw_port" <<'PY' || fail "edgegateway did not become healthy"
import sys
import urllib.request
with urllib.request.urlopen(f"http://127.0.0.1:{sys.argv[1]}/healthz", timeout=1) as r:
    sys.exit(0 if r.status == 200 else 1)
PY

"$py" - "$gw_port" "$upstream" "$work/out/gateway.json" <<'PY'
import json
import sys
import urllib.request

gw_port, upstream, out_path = sys.argv[1:4]
base = f"http://127.0.0.1:{gw_port}"


def request(method, path, payload=None):
    data = None
    headers = {}
    if payload is not None:
        data = json.dumps(payload).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=20) as resp:
        return resp.status, resp.read().decode("utf-8")


health_status, _ = request("GET", "/healthz")
models_status, models_body = request("GET", "/v1/models")
if models_status != 200 or "qwen3.5-0.8b" not in models_body:
    raise SystemExit(f"models passthrough failed: {models_status} {models_body}")

tool = {
    "type": "function",
    "function": {
        "name": "echo",
        "description": "Echo text back.",
        "parameters": {
            "type": "object",
            "properties": {"text": {"type": "string"}},
            "required": ["text"],
            "additionalProperties": False,
        },
    },
}
chat_status, chat_body = request("POST", "/v1/chat/completions", {
    "model": "qwen3.5-0.8b",
    "messages": [{"role": "user", "content": "Please echo hello."}],
    "tools": [tool],
})
chat = json.loads(chat_body) if chat_body else {}
content = ""
try:
    content = chat["choices"][0]["message"]["content"]
except Exception:
    pass
if chat_status != 200 or content != "the echo tool returned hello":
    raise SystemExit(f"echo tool loop failed: {chat_status} {chat_body}")

mcp_status, mcp_body = request("POST", "/mcp", {
    "jsonrpc": "2.0",
    "id": 1,
    "method": "initialize",
    "params": {
        "protocolVersion": "2025-03-26",
        "capabilities": {},
        "clientInfo": {"name": "conformance", "version": "1"},
    },
})
mcp = json.loads(mcp_body) if mcp_body else {}
result = mcp.get("result") or {}
mcp_server = (result.get("serverInfo") or {}).get("name")
mcp_protocol = result.get("protocolVersion")

list_status, list_body = request("POST", "/mcp", {"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
tools_list = ((json.loads(list_body).get("result") or {}).get("tools") or []) if list_body else []
has_echo = any(t.get("name") == "echo" for t in tools_list if isinstance(t, dict))

result = {
    "gateway_health": health_status == 200,
    "gateway_models_passthrough": models_status == 200 and "qwen3.5-0.8b" in models_body,
    "gateway_tool_loop": {"content": content, "status": chat_status},
    "mcp_initialize": {"server": mcp_server, "protocol": mcp_protocol, "status": mcp_status},
    "mcp_tools_list_has_echo": list_status == 200 and has_echo,
}
with open(out_path, "w", encoding="utf-8") as f:
    json.dump(result, f, indent=2, sort_keys=True)
    f.write("\n")

expected_ok = (
    result["gateway_health"]
    and result["gateway_models_passthrough"]
    and result["gateway_tool_loop"]["status"] == 200
    and result["gateway_tool_loop"]["content"] == "the echo tool returned hello"
    and result["mcp_initialize"]["server"] == "goedgeinfer"
    and result["mcp_initialize"]["protocol"] == "2025-03-26"
    and result["mcp_tools_list_has_echo"]
)
if not expected_ok:
    raise SystemExit(f"gateway checks failed: {json.dumps(result, sort_keys=True)}")
PY

cat > "$work/cases.jsonl" <<'EOF'
{"id":"conformance_weather_repair","prompt":"What's the weather in Boston in metric units?","tools":[{"type":"function","function":{"name":"get_weather","description":"Get the current weather for a city.","parameters":{"type":"object","properties":{"city":{"type":"string"},"unit":{"type":"string","enum":["metric","imperial"]}},"required":["city"],"additionalProperties":false}}}],"expect":{"tool":"get_weather","arguments":{"city":"Boston","unit":"metric"}}}
EOF

run_schemaeval() {
  name=$1
  model=$2
  mode=$3
  attempts=$4
  want_exit=$5
  shift 5
  set +e
  "$schemaeval_bin" --server "$upstream" --model "$model" --cases "$work/cases.jsonl" \
    --mode "$mode" --repair-attempts "$attempts" --timeout 20s \
    --json-out "$work/out/$name.json" > "$work/out/$name.out" 2> "$work/out/$name.err" "$@"
  got=$?
  set -e
  if [ "$got" -ne "$want_exit" ]; then
    echo "gate: schemaeval case $name: expected exit $want_exit, got $got" >&2
    cat "$work/out/$name.out" >&2
    cat "$work/out/$name.err" >&2
    exit 1
  fi
}

run_schemaeval raw raw-model raw 1 0
run_schemaeval repair repair-model native-repair 2 0
run_schemaeval reject bad-model raw 1 1

"$py" - "$work/out" "$out" "$platform" "$commit" <<'PY'
import json
import pathlib
import sys

src = pathlib.Path(sys.argv[1])
out = pathlib.Path(sys.argv[2])
platform, commit = sys.argv[3:5]


def load(path):
    return json.loads(path.read_text(encoding="utf-8"))


def summarise(name, want_exit):
    path = src / f"{name}.json"
    data = load(path)
    result = (data.get("results") or [{}])[0]
    return {
        "exit": want_exit,
        "cases": data.get("cases"),
        "passed": data.get("passed"),
        "parse_errors": data.get("parse_errors"),
        "validate_errors": data.get("validate_errors"),
        "mode": data.get("mode"),
        "result": {
            "id": result.get("id"),
            "passed": result.get("passed"),
            "tool": result.get("tool"),
            "arguments": result.get("arguments"),
            "attempts": result.get("attempts"),
            "expectation": result.get("expectation"),
        },
    }


cases = {
    "gateway": load(src / "gateway.json"),
    "schemaeval_raw": summarise("raw", 0),
    "schemaeval_repair": summarise("repair", 0),
    "schemaeval_reject": summarise("reject", 1),
}

if cases["schemaeval_raw"]["passed"] != 1 or cases["schemaeval_raw"]["result"]["attempts"] != 1:
    raise SystemExit(f"raw schemaeval did not pass on first attempt: {cases['schemaeval_raw']}")
if cases["schemaeval_repair"]["passed"] != 1 or cases["schemaeval_repair"]["result"]["attempts"] != 2:
    raise SystemExit(f"repair schemaeval did not pass on second attempt: {cases['schemaeval_repair']}")
if cases["schemaeval_reject"]["passed"] != 0:
    raise SystemExit(f"reject schemaeval unexpectedly passed: {cases['schemaeval_reject']}")

canonical = {"schema_version": "goedgeinfer-ci-gate/1", "cases": cases}
# Force LF line endings so the bytes match across Linux, macOS and Windows.
(out / "cases.json").write_text(json.dumps(canonical, indent=2, sort_keys=True) + "\n", encoding="utf-8", newline="\n")
summary = dict(canonical)
summary["platform"] = platform
summary["commit"] = commit
summary["commands"] = {
    "edgegateway_healthz": True,
    "edgegateway_models": True,
    "edgegateway_tool_loop": True,
    "mcp_initialize": True,
    "mcp_tools_list": True,
    "schemaeval_raw": True,
    "schemaeval_repair": True,
    "schemaeval_reject": True,
}
(out / "summary.json").write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n", encoding="utf-8", newline="\n")
PY

cp "$work/out/edgegateway.log" "$out/edgegateway.log"
echo "gate: PASS on $platform (edgegateway tool loop/MCP and schemaeval raw/repair/reject)"
