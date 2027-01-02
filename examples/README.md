# Examples

Small runnable examples for the pure-Go pivot tools. They assume a local
`llama-server` is already running a GGUF model (see the
[README](../README.md) Quick start).

| Example | What it shows |
|---|---|
| [tool-calling.sh](tool-calling.sh) | Send an OpenAI-compatible tool-calling request through `edgegateway` and print the validated response. |

## tool-calling.sh

```sh
# 1. Start llama-server with a small tool-capable model (CPU only):
llama-server -m models/Qwen3.5-0.8B-Q4_K_M.gguf --port 8080 -c 2048 -t 2 -ngl 0 --reasoning off

# 2. Start the gateway in front of it:
go run ./cmd/edgegateway --listen :8090 --upstream http://127.0.0.1:8080 --model qwen3.5-0.8b

# 3. Send the example request:
bash examples/tool-calling.sh
```

Set `GATEWAY_URL` to point the script at a different gateway address
(default `http://127.0.0.1:8090`). Useful response headers include
`X-GoEdgeInfer-Strategy` and `X-GoEdgeInfer-Validation`; see
[docs/gateway.md](../docs/gateway.md) for server-side tool execution, approval
gates, MCP and grounding verification.

Add `--execute-tools --builtin-tools echo,get_time` to the gateway command to
let it run the `echo` and `get_time` tools server-side. The tool loop and
allowlist are documented in [docs/gateway.md](../docs/gateway.md#allowlisted-server-side-tool-loop).
