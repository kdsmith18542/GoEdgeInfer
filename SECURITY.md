# Security Policy

## Supported versions

GoEdgeInfer is pre-1.0 and has no tagged releases yet. Security fixes are
applied to the latest commit on `master` only; older commits and side branches
are unsupported.

## Reporting a vulnerability

Please report suspected vulnerabilities privately through GitHub's private
vulnerability reporting:

<https://github.com/kdsmith18542/GoEdgeInfer/security/advisories/new>

In the GitHub UI: **Security → Advisories → Report a vulnerability**.

- Do **not** open a public issue, discussion, or pull request for a suspected
  vulnerability.
- Do **not** include secrets, tokens, private keys, or live exploit details in
  public issues or logs.
- Include the affected commit, component/route, reproduction steps, impact,
  and any suggested fix or patch you can share.

This is a best-effort, solo-maintained project. We aim to acknowledge reports
within 3 business days and provide an initial assessment within 7 business
days, and we will coordinate disclosure timing with you.

**Safe harbor:** good-faith security research that avoids privacy violations,
data destruction, service disruption, and social engineering is welcome. Do
not test against deployments you do not own or lack permission to test.

**Scope:** this repository and its default configuration. Out of scope:
third-party services and dependencies (report upstream), denial-of-service via
resource exhaustion on deployments you do not own, findings that require
compromised credentials or host access, and missing hardening headers without
a demonstrated impact.

## Secrets

- **No secrets in the repo. Ever.** No API keys, private keys, TLS keys,
  wallet seeds, or tokens in code, configs, or history.
- Runtime secrets must come from environment variables or a vault. The values
  in `configs/config.yaml` (`changeme-supersecret-key`, `changeme-jwt-secret`,
  `minioadmin`) are local-development placeholders and must be overridden in
  any real deployment.
- CI rejects tracked `*.key`/`*.pem` files and PEM private-key blocks.
  GitHub-native secret scanning and push protection are enabled on the
  repository, `.github/workflows/security.yml` runs gitleaks over the working
  tree and git history, and `.github/workflows/codeql.yml` runs CodeQL code
  scanning on push/PR and weekly.
- **Historical test fixtures (corrected record):** `configs/server.key`,
  `configs/public_key.pem`, `configs/server.crt`, and `configs/ca.crt` were
  synthetic placeholder fixtures added in the 2025-07 initial development
  commits and removed from the tree in 2026-10. They contained obvious
  markers (`blueprinttestkeyforserver` /
  `randomtestservercertforblueprintdocsonly`) and were never usable
  credentials; no rotation was required. They remain in git history, and
  `.gitleaks.toml` allowlists those exact synthetic markers. (The previous
  version of this file incorrectly said they were committed in 2026-05 and
  rotated; see `plan.md` A5.4.)
- If you ever find a real secret in the tree or history, treat it as
  compromised: rotate it immediately and report it privately using the link
  above.

## Current security model (as built, reviewed 2026-12-30)

- `/health` and `/metrics` are unauthenticated.
- All `/api/v1/*` routes — including `/api/v1/public/health` — require an
  `X-API-Key` header (or `api_key` query parameter). Management routes under
  `/api/v1/mgmt/*` additionally require a Bearer JWT when `jwt.enabled` is
  true; the algorithm is pinned to `jwt.algorithm` (`HS256` with
  `jwt.secret`, or `RS256` with RSA ≥2048-bit `jwt.public_key_pem` inline/file
  or `jwt.jwks_url` with caching/kid refresh). Issuer, audience (string/array),
  exact role, and exact scope claims are checked. `/api/v1/mgmt/system/config`
  is admin-only.
- Rate limiting is a single process-wide token bucket (10 rps, burst 20), not
  per-key; per-key limits are not implemented.
- Request IDs are added as `X-Request-ID`. Audit events are structured log
  lines, not a durable audit store.
- Model files are untrusted native-code inputs. SHA256 is computed at load.
  When `signature_verification.enabled` is true, an RSA public key of **at
  least 3072 bits** at `signature_verification.public_key_pem` is required and
  verification runs **before** registration (failed models are not
  retrievable):
  - If the model directory contains `manifest.json` and `manifest.json.sig`
    (base64 RSA-PSS SHA-256 over the raw manifest bytes), the manifest
    signature and the model file's SHA-256 against its manifest entry are
    verified. Manifests support `version: 1`, canonical relative slash paths
    with hex SHA-256 entries; absolute/traversal/duplicate paths, unknown
    fields, and unlisted files are rejected. `require_manifest: true` requires
    a manifest and disables legacy fallback.
  - Otherwise `<path>.sig` (base64 RSA-PSS SHA-256 signature over the model
    file) is verified. The old dead ECDSA helper was removed (A5.2,
    2026-12-31).
  - Example signing: write `manifest.json`, then
    `openssl dgst -sha256 -sigopt rsa_padding_mode:pss -sigopt rsa_pss_saltlen:auto -sign key.pem -out manifest.sig manifest.json && base64 -w0 manifest.sig > manifest.json.sig`
    (never commit private keys).
  Model execution can run in a separate model worker process by setting
  `execution_provider.isolation: subprocess` (default `inprocess`). The
  subprocess engine (`internal/inference`) spawns the same binary with
  `--model-worker`, communicates over private pipe fds 3/4 with gob framing,
  sets Linux `PR_SET_NO_NEW_PRIVS` in the child, configures a parent-death
  SIGKILL and its own process group (killed on shutdown/discard), and contains
  worker crashes: in-flight calls fail, the server stays up, and the next call
  respawns a fresh worker (loaded models must be reloaded). This is process
  isolation, not a full kernel sandbox: the child still runs as the same OS
  user with normal filesystem/network access; namespaces/seccomp/Landlock
  hardening remains future work. Restrict registry write access for untrusted
  uploads.
- Go is pinned at 1.27.5 (post-quantum hybrid TLS X25519MLKEM768 negotiated by
  default; copy test verifies) and ONNX Runtime is pinned at 1.32.0 (≥1.27.0
  floor) in CI, scripts, and Dockerfile. CI runs pinned `govulncheck v1.11.0`;
  gRPC enforces `x-api-key` metadata auth on unary/stream RPCs when `api_key`
  is configured and does not register server reflection (tested). Remaining
  Remaining A5.6 verification: Docker image build on a Docker host (no local
  daemon) and stronger kernel-level sandboxing (namespaces/seccomp/Landlock)
  beyond the opt-in process-isolated model worker; project governance is
  documented in `GOVERNANCE.md`; GGUF support is future.
