# `goedgeinferctl`

```sh
goedgeinferctl --server <url> --apikey <key> [--token <jwt>] <command> [args...]
# or:
export GOEDGEINFER_SERVER=http://localhost:8080
export GOEDGEINFER_APIKEY=yourkey
export GOEDGEINFER_TOKEN=your-jwt   # optional; sent as Authorization: Bearer for mgmt
```

> Corrected 2026-12-30: the previous claim that
> `cmd/goedgeinferctl/contract_test.go` boots a live server and runs every
> command was false — no such file exists. Actual unit tests are in
> `cmd/goedgeinferctl/main_test.go` (request helper error handling, JWT
> generation/validation, batch runner, CLI usage/error paths). A full
> live-server contract test now exists as `contract_test.go` (router-backed
> httptest server with mock engine; A9 closed for CLI routes).

| Command | Maps to |
|---|---|
| `list-models` | `GET /api/v1/models` |
| `load-model <id> <path> [version]` | `POST /api/v1/models` |
| `unload-model <id>` | `DELETE /api/v1/models/:id` |
| `reload` | `POST /reload` (wired reload signal) |
| `list-remote` | `GET /api/v1/mgmt/remote/models` |
| `upload-remote <local> <key>` | `POST /api/v1/mgmt/remote/upload` |
| `delete-remote <key>` | `POST /api/v1/mgmt/remote/delete` |
| `cleanup-cache <dir> <keep...>` | `POST /api/v1/mgmt/remote/cleanup` |
| `batch-infer <jsonl> <model> [version] [json\|table\|quiet]` | `POST /api/v1/infer/:model` per line |
| `jwt generate <secret> <alg> <iss> <aud> <role> <scope> [expire_min]` | local JWT mint (HS256 only) |
| `jwt validate <token> <secret> <alg>` | local JWT check (HS256 only) |

Notes (verified at HEAD):

- The CLI sends `X-API-Key` plus `Authorization: Bearer <token>` when
  `--token` / `GOEDGEINFER_TOKEN` is set. Management commands against a server
  with `jwt.enabled: true` need a token satisfying its configured
  issuer/audience/role/scope; local `jwt generate` can mint an HS256 token.
- `reload` targets `POST /reload` (`{"status":"reload_triggered"}`, `429` if
  a reload is already pending). The management route
  `/api/v1/mgmt/system/reload` now signals the same reload channel (audited).
- `batch-infer` sends inputs sequentially and emits one result per line/entry.
- Both the flag parser and the package-level `--server`/`--apikey` variables
  are synchronized in `runCLI`, so flags are no longer silently ignored.

## Tests

```bash
go test ./cmd/goedgeinferctl/
```

Tests cover helper behavior, JWT functions, batch runner, usage errors, and a
router-backed contract test (`contract_test.go`) that boots the real API router
with mock engine/remote manager and exercises CLI commands end-to-end
(list/load/unload models, reload, remote list/upload/delete/cleanup, batch
infer, JWT generate/validate).
