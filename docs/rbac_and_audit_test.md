# RBAC, Audit, and Security Test Coverage

> Corrected 2026-12-30. This file previously claimed tests for a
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

- Middleware tests: `internal/middleware/jwt_test.go`,
  `internal/middleware/apikey_test.go`, `internal/middleware/rate_limit_test.go`.
- HTTP handlers: `internal/api/handlers_test.go`.
- CLI unit tests: `cmd/goedgeinferctl/main_test.go` (usage/error paths, JWT
  generation/validation, batch runner; no live router contract test yet —
  see `docs/cli.md`).

## Actual management behavior

- Management routes are under `/api/v1/mgmt/*` and require the global API key;
  when `jwt.enabled` is true they additionally pass through `JWTMiddleware`
  (configured issuer/audience/role/scope checks). `/mgmt/system/config` is
  admin-only; `/mgmt/remote/models` checks role `admin` or `ops`.
- Audit logging is structured logs (`auditLog` in `handlers.go` and package
  `auditLog`), emitted for inference events, model info, and remote list; not
  every management action is audit-logged and there is no durable audit store.

## Gaps to add tests for (A5 / C3)

- Full router JWT/RBAC integration tests (including `/mgmt/system/config`).
- Audit log field assertions and coverage of all management actions.
- Live CLI ↔ server contract test (plan.md A9 acceptance not yet met).
