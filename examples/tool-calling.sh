#!/usr/bin/env bash
# Example: send a tool-calling request through edgegateway to a local llama-server.
#
# 1. Start llama-server with a small tool-capable model, for example Qwen3.5-0.8B:
#    llama-server -m models/Qwen3.5-0.8B-Q4_K_M.gguf --port 8080 -c 2048 -t 2 -ngl 0 --reasoning off
# 2. Start the gateway in front of it:
#    go run ./cmd/edgegateway --listen :8090 --upstream http://127.0.0.1:8080 --model qwen3.5-0.8b
# 3. Run this script:
#    bash examples/tool-calling.sh
set -euo pipefail

GATEWAY_URL="${GATEWAY_URL:-http://127.0.0.1:8090}"

curl -sS "${GATEWAY_URL}/v1/chat/completions" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "qwen3.5-0.8b",
    "messages": [
      {"role": "user", "content": "What time is it? Use the get_time tool."}
    ],
    "tools": [
      {
        "type": "function",
        "function": {
          "name": "get_time",
          "description": "Return the current time. Optionally choose a format.",
          "parameters": {
            "type": "object",
            "properties": {
              "format": {"type": "string", "enum": ["rfc3339", "unix", "human"]}
            },
            "additionalProperties": false
          }
        }
      }
    ],
    "tool_choice": "auto"
  }'
echo
