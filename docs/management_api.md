# GoEdgeInfer Model Management API

> Updated 2026-12-30: this file previously documented pre-pivot routes
> (`/models`, `/reload`, API-key-only management). The router is the source of
> truth; see `docs/API.md` for the full verified route table.

All routes below are under `/api/v1`. They require the `X-API-Key` header (or
`api_key` query parameter) and are covered by the process-wide rate limiter.

## Model endpoints (API key)

| Method | Path | Body | Responses |
|---|---|---|---|
| GET | `/models` | — | `200 {"models":[...]}` (see known gap in `docs/API.md`) |
| POST | `/models` | `{"model_id":"...","model_path":"...","version":"optional"}` | `200 {"model_id","version","status":"model_loaded"}`; `409` duplicate; `500` load error |
| GET | `/models/:model_id` | — | `200` model info; `404` |
| DELETE | `/models/:model_id` | — | `200 {"status":"success","message":"model <id> unloaded successfully"}`; `404` |
| GET | `/models/:model_id/versions/:version` | — | `200` version info; `404` |
| DELETE | `/models/:model_id/versions/:version` | — | registered, but version param is currently ignored by the handler (see `docs/API.md` known gaps) |

Model IDs and versions must not contain `:`; empty IDs are rejected.

## System management (`/api/v1/mgmt/system/*`)

Requires API key; when `jwt.enabled` is true, also requires a Bearer JWT
matching the configured issuer/audience/role/scope.

| Method | Path | Notes |
|---|---|---|
| POST | `/mgmt/system/reload` | currently returns `{"status":"reloaded"}` without reloading. The wired reload signal is the legacy `POST /reload` route (API key only) |
| GET | `/mgmt/system/config` | admin role only when JWT enabled; returns JWT config and version info |

## Remote registry and cache management

See `docs/cache_and_registry_api.md` and `docs/remote_registry_api.md`; routes
are `/api/v1/mgmt/remote/{models,upload,delete,cleanup}`.
