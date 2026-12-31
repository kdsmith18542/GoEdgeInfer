# Security, RBAC, and Audit Logging

> Corrected 2026-12-30 against current code. The old `/mgmt/security_config`
> endpoint and "all management actions are audit-logged" claims were stale.

## API key authentication

- `middleware.APIKeyAuthMiddleware` applies to all routes registered after
  setup except `/health` and `/metrics` (which are registered before it).
- Every `/api/v1/*` route — including `/api/v1/public/health` — requires
  `X-API-Key: <key>` (or `?api_key=<key>`).
- The API key is compared to `api_key` from config (a local-dev placeholder in
  `configs/config.yaml`; override in real deployments).

## JWT and RBAC

- Management routes under `/api/v1/mgmt/*` use `JWTMiddleware` only when
  `jwt.enabled` is true. The middleware requires
  `Authorization: Bearer <token>` and pins the configured algorithm
  (`jwt.WithValidMethods`): HS256 with `jwt.secret`, or RS256 with
  `jwt.public_key_pem` (inline PEM or file path, RSA ≥2048 bits) or
  `jwt.jwks_url` (cached JWKS, `kid` selection, RSA ≥2048 bits). It checks
  issuer, audience (string or array), exact `role`, and exact space-delimited
  or array `scope` claims when configured.
- `role`/`scope` checks in the middleware return `403`; missing/invalid token
  returns `401`.
- Handler-level role checks: `/api/v1/mgmt/system/config` requires role
  `admin`; `/api/v1/mgmt/remote/models` uses `requireRole(c, "admin", "ops")`.
  Other management handlers rely on the middleware's configured claims.
- When JWT is disabled, `/api/v1/mgmt/*` is protected only by the API key.
- gRPC enforces the same `api_key` via `x-api-key` metadata on unary and
  streaming RPCs (constant-time compare; `Unauthenticated` on failure) when
  `api_key` is configured. gRPC server reflection is not registered. The gRPC
  listener is plaintext; front it with TLS or bind loopback before exposure;
  see `docs/API.md`.

Example JWT claims:

```json
{
  "iss": "myorg",
  "aud": "goedgeinfer",
  "role": "admin",
  "scope": "manage",
  "exp": 1735689600
}
```

## Rate limiting

One global token bucket per process (10 rps, burst 20) shared by all clients
and keys, skipping `/health` and `/metrics`. Per-key rate limits are not
implemented.

## Audit logging

- `API.auditLog` logs structured zap fields (`action`, details, request ID,
  client IP) for inference start/success/error/cancel, batch events, model
  info, and remote model listing.
- Package-level `auditLog` logs `AUDIT` with `user` from `jwt_claims` and
  action/details.
- Logs go to process output; there is no durable audit trail/database yet.
- Remote management actions (list/upload/delete/cleanup), model
  load/unload/error, and system reload requests (API and legacy `/reload`) log
  audit events.

## Model integrity

See `SECURITY.md`: SHA256 is computed at load; when
`signature_verification.enabled` is true, an RSA public key ≥3072 bits is
required and either a signed model-directory `manifest.json` (+ `.sig`,
verifying signature and model file hash against its manifest entry) is used
when present, or legacy `<path>.sig`; `require_manifest: true` requires a
manifest. Verification runs before registration; failed models are not
registered. Model worker isolation (A5.6) remains future work.

## Live security config endpoint

- `GET /api/v1/mgmt/system/config` (admin only when JWT enabled) returns the
  non-secret JWT config (including fields as loaded) and version info.
  There is no `/mgmt/security_config` route.

---

# CLI Scripting & Batch Inference

## Batch inference

`goedgeinferctl batch-infer <input_jsonl_file> <model_id> [version] [output_format]`
where format is `json` (default), `table`, or `quiet`. Each JSON line is sent
to `POST /api/v1/infer/:model_id`.

## JWT management

- `goedgeinferctl jwt generate <secret> <algorithm> <issuer> <audience> <role> <scope> [expire_minutes]`
  (HS256 only; default 60 minutes)
- `goedgeinferctl jwt validate <token> <secret> <algorithm>` (HS256 only)

Example:

```sh
goedgeinferctl batch-infer data.jsonl mnist_model latest table
goedgeinferctl jwt generate mysecret HS256 myorg goedgeinfer admin manage 60
```

Note: `goedgeinferctl` sends `X-API-Key` plus `Authorization: Bearer` when
`--token` / `GOEDGEINFER_TOKEN` is set. Management commands (`reload`,
`list-remote`, `upload-remote`, `delete-remote`, `cleanup-cache`) against a
server with `jwt.enabled: true` need a token satisfying the configured
issuer/audience/role/scope (local `jwt generate` mints HS256 tokens).
