# RBAC, Audit, and Security Test Coverage

> Updated 2026-12-31. This file previously claimed tests for a
> `/mgmt/security_config` endpoint (which does not exist) and implied full
> integration coverage. Actual coverage is described below.

## Current tests

`internal/api/rbac_audit_test.go` contains unit-level tests that construct a
`gin.Context` directly and call handlers:

- `TestMgmtRBAC_AdminAllowed`: sets `jwt_claims` role `admin` and calls
  `ListRemoteModels`, asserting the response is not `403`.
- `TestMgmtRBAC_NonAdminDenied`: sets role `user` and calls
  `ListRemoteModels`, asserting `403` from `requireRole(c, "admin", "ops")`.
- `TestAuditLog_Called`: calls the package-level `auditLog` helper with a fake
  context and asserts it does not panic; it does not assert log output.

These do **not** exercise `JWTMiddleware` through the router, do not test the
admin-only `/api/v1/mgmt/system/config` handler or other management routes,
and do not verify audit log fields/output.

## Related coverage elsewhere

- Middleware tests: `internal/middleware/jwt_test.go` (HS256/RS256/JWKS,
  claim checks), `internal/middleware/apikey_test.go`,
  `internal/middleware/rate_limit_test.go`.
- HTTP handlers: `internal/api/handlers_test.go` (including reload channel
  signal/429/503, versioned unload, audit calls).
- CLI tests: `cmd/goedgeinferctl/main_test.go` (usage/error/JWT/batch) and
  `cmd/goedgeinferctl/contract_test.go` (router-backed httptest contract test
  covering CLI commands against the real API router with mock engine/remote
  manager).

## Actual management behavior

- Management routes are under `/api/v1/mgmt/*` and require the global API key;
  when `jwt.enabled` is true they additionally pass through `JWTMiddleware`
  (configured issuer/audience/role/scope checks). `/mgmt/system/config` is
  admin-only; `/mgmt/remote/models` checks role `admin` or `ops`.
- Audit logging is structured logs (`auditLog` in `handlers.go` and package
  `auditLog`), emitted for inference/batch events, model info, model
  load/unload/errors, system reload requests (API + legacy `/reload`), and
  remote list/upload/delete/cleanup. There is no durable audit store.

## Remaining test opportunities

- Full router JWT/RBAC integration tests (including `/mgmt/system/config`).
- Audit log field assertions (tests currently exercise audit code paths but do
  not capture structured log output).
- gRPC auth/reflection integration tests exist in `internal/grpcapi/auth_test.go`.
