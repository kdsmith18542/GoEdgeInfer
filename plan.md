# GoEdgeInfer — Build Plan

Date: 2026-10-13. Author: Keith, with review by Muse.
Status: Phase A shipped (2026-10-14). Phase A.5 in progress (verified
2026-12-30); Phase B not started.
Revised 2026-12-07: December verification at HEAD found three Phase A claims
that do not hold (see Phase A.5); a hardening phase is inserted before B, and
the platform position is made explicit. Original text preserved; corrections
are dated.

**Status review 2026-12-30 (docs + repo hardening pass):** A5.1 is partial
(CI fixed and green; Dockerfile still lacks proto codegen and pins Go 1.23 /
ORT 1.22); A5.2 not started (dead ECDSA + unwired RSA-PSS + register-before-
verify remain; docs now state this honestly); A5.3 not started (go.mod still
1.23); A5.4 corrected in SECURITY.md 2026-12-30; A5.5 decided below; A5.6 not
started (ORT 1.22.0 below 1.27 floor). Also verified: the `queue.mode`
realtime/durable pivot is documented in docs but not implemented (app always
wires BadgerDB; tracked in B5), per-key rate limiting is still global/process
(C3), API `defaultModelManager` list/info is a placeholder, versioned
DELETE ignores `:version`, `/api/v1/mgmt/system/reload` is a stub while legacy
POST /reload is wired, gRPC has no auth, and the A9 live CLI contract test
does not exist (unit tests only). Docs were rewritten to match HEAD where
possible; see gitignored `internal-docs/planning/doc-review-2026-12-30.md`
for the full list.

## North star

A metered, multi-tenant inference server for quantized small models on CPU-only
edge hardware — with crypto + fiat billing. The product is the *SaaS-ification*
(metering, tenancy, billing, OpenAI-compatible API), not the inference kernels;
llama.cpp and ONNX Runtime already exist and are not to be reimplemented.

Non-goals: training, GPU-cluster orchestration, K8s operators, new model formats
beyond ONNX / TFLite / GGUF, rebuilding inference kernels.

## Verified starting state (2026-10-13)

More built than the README claims (README/docs describe the old mock; treat all
docs as suspect until Phase A7):

- `internal/inference/onnx_runtime.go` — real ONNX Runtime engine: LoadModel /
  Predict / BatchPredict via `yalue/onnxruntime_go`. CUDA provider optional.
- `internal/inference/tflite_engine_cgo.go` + `tflite_engine_mock.go` — cgo and
  mock TFLite engines.
- `internal/inference/engine.go` — `Engine` interface + `BaseEngine` (whose
  Predict returns `ErrNotImplemented`) + `MockEngine`.
- `internal/model/model.go` — `ModelManager` with SHA256 integrity check and
  ECDSA signature verification on load; S3/MinIO download support; versioned
  model keys (`id:version`).
  **Correction (2026-12-07, verified at HEAD):** signature verification does
  not run in production. The RSA-PSS verifier in `internal/security` is
  constructed only in its own test; `ModelManager`'s ECDSA branch depends on
  metadata that no non-test code sets. Two contradictory verifiers exist and
  neither executes. Worse, `LoadModel` registers the model and logs success
  *before* verification and never deregisters on failure, so a
  failed-verification model stays retrievable. Fixed in Phase A.5.
- `internal/worker/pool.go` + `internal/persistence/queue.go` — goroutine worker
  pool with BadgerDB persistent queue and startup recovery.
- `internal/api/` (gin), `internal/grpcapi/`, `internal/middleware/` (API key,
  JWT, RBAC, rate limit, request ID), `pkg/metrics` (Prometheus),
  OpenTelemetry tracing, `cmd/goedgeinferctl` CLI, `proto/infer.proto`.
- 7 commits, last 2026-05-20. Go 1.23. Tests exist per package.

---

## Phase A — Correctness & hygiene (target: 2–3 weeks solo)

Do not start Phase B until A1–A3 are done. These are correctness and safety, not
features.

### A1. Fix the Predict data race (P0) ✅ 2026-10-14

File: `internal/inference/onnx_runtime.go` (`Predict`, ~L341).

Bug: input/output tensors are allocated once at `LoadModel`; `Predict` takes
`RLock`, copies the model pointer, releases the lock, then writes request data
into the *shared* input tensor and runs the session. Concurrent requests
interleave tensor writes → silently corrupt results.

Fix: per-model session pool. At load, create N session+tensor sets per model
(N = config, default = worker pool size); `Predict` checks one out via channel,
uses it exclusively, checks it back in. Same treatment for the TFLite cgo
engine if it shares tensors.

Acceptance:
- New test hammers one loaded model from 32 goroutines × 200 requests with
  distinct inputs under `go test -race ./...` — zero races, all outputs correct.
- p99 latency regression < 15% vs single-flight baseline.

### A2. Configurable ONNX Runtime library path (P0) ✅ 2026-10-14

File: `internal/inference/onnx_runtime.go` (`NewONNXRuntimeEngine`, ~L40).

Bug: shared-library path hardcoded to
`$HOME/onnxruntime/onnxruntime-linux-x64-1.22.0/lib/libonnxruntime.so`.
Breaks on any other machine, container, or CI.

Fix: `config.yaml` `onnxruntime.lib_path` + env override `ORT_LIB_PATH`;
fallback search of well-known locations; clear error listing what was tried.
Dockerfile downloads the pinned ORT release at build time (pin version in one
place, e.g. `scripts/ort-version.txt`).

Acceptance: fresh `git clone` → `docker build` → `docker run` serves the test
model with no host-side ORT install.

### A3. Secrets hygiene (P0) ✅ 2026-10-14

`configs/` currently commits `server.key`, `server.crt`, `ca.crt` to a public
repo. They are in git history forever.

Fix: rotate anything that was ever real; delete from tree; gitignore
`*.key`, `*.pem` (keep `*.crt` only if test fixtures, clearly labeled);
document in a new `SECURITY.md` that secrets come from env/vault, never the
repo. If any committed key was ever used in production, treat it as
compromised.

Acceptance: `git log --all -- configs/*.key` shows no keys added after this
date; `SECURITY.md` exists; CI fails if a private key is added
(pre-commit hook or CI grep).

### A4. Quantized dtype support (P1) ✅ 2026-10-14

Tensors are hardcoded float32. For an *edge* server this is table stakes.

Fix: extend tensor creation/conversion to int8/uint8 (read dtype from
`ort.GetInputOutputInfo`); keep float32 default.

Acceptance: load a quantized (int8) ONNX model, predict, correct output.

### A5. Honest batching (P1) ✅ 2026-10-14 (rename path)

`BatchPredict` currently loops `Predict` sequentially — no throughput gain,
misleading name.

Fix: implement true batched inference through the ORT batch dimension where
the model supports it; otherwise rename to `PredictSequential` and document
the limitation. Do not ship a lie in a public API.

**Shipped (2026-10-14):** rename path. `PredictSequential` is the honest
name; `BatchPredict` delegates to it and documents sequential execution in
the interface. Fused batching is Phase B3.

Acceptance: benchmark in `docs/benchmarks.md` showing tokens/sec for batch=1
vs batch=8, or the rename + doc.

### A6. Multi-input models (P1) ✅ 2026-10-14

`Predict` uses only the first input tensor ("Only support single input for
now" comment, ~L371).

Fix: accept `map[string]interface{}` keyed by input name; keep the
single-slice form as shorthand for single-input models.

Acceptance: test with a 2-input ONNX model.

### A7. Documentation sync (P1) ✅ 2026-10-14

README still says `/api/v1/infer` and `/api/v1/models/load` are "not
implemented yet"; `docs/API.md` documents mock responses (`mock_class_1`).
Rewrite README + `docs/API.md` from the actual router (`internal/api/router.go`
+ `handlers.go`). Delete anything describing behavior that doesn't exist.

Acceptance: a new user can go from README to a successful real prediction
without hitting a documented endpoint that lies.

### A8. Version-key validation (P2) ✅ 2026-10-14

Model keys are `id + ":" + version` by string concat. Reject IDs/versions
containing `:` (and empty IDs) at load time.

### A9. CLI/server API contract mismatch (P1) ✅ 2026-10-14

`cmd/goedgeinferctl` and the server disagree on every route. The CLI calls
`GET /models`, `POST /reload`, `POST /predict/:id`, `GET /remote_models`,
etc.; the router (`internal/api/router.go`) serves those under `/api/v1`
(`GET /api/v1/models`, `POST /api/v1/mgmt/system/reload`,
`POST /api/v1/infer/:model_id`, `GET /api/v1/mgmt/remote/models`). The CLI is
broken against its own server. Additionally, `runCLI` parses `--server` /
`--apikey` into a local FlagSet while `doRequest` reads the package-level
flags, so CLI flags are silently ignored (only env vars work).

Fix: point the CLI at the router's contract (the server is source of truth);
make `doRequest` use the parsed flag values. Add a contract test that boots
the server and runs every CLI command against it.

Acceptance: `goedgeinferctl --server http://localhost:8080 --apikey $KEY
list-models` (and every other command) succeeds against a live server.

---

## Phase A.5 — December 2026 hardening (inserted 2026-12-07, ~1 week)

Phase A shipped, but verification at HEAD (2026-12-04/05) found that three of
its acceptance claims do not hold. Do not start Phase B on a red base.

### A5.1 CI repair (P0) — PARTIAL (2026-12-30: CI green; Dockerfile still broken)

`.gitignore` ignores `*.pb.go`; `proto/` ships only `infer.proto`; `ci.yml`
has no protoc step. A clean checkout cannot typecheck, so CI (and both
Docker builds, which share the hole) cannot go green — the Cross-cutting CI
requirement below is currently fiction, and A2's "fresh clone → docker build"
acceptance fails with it.

Fix: generate proto stubs in CI and in the Dockerfile (pinned protoc +
plugins), or commit the stubs and drop the gitignore lines. Either path is
fine; pick one and make local, CI, and Docker agree.

Acceptance: fresh clone → CI green (vet, lint, `go test -race ./...`) →
`docker build` serves the test model. No local codegen step required.

**2026-12-30 status:** CI is green after commits 0f161a5/60704a5/20cacd7
(generate proto + create ONNX test model in CI). Dockerfile still installs
protoc but never installs the Go plugins or runs `go generate`, so a fresh
clone Docker build still fails; it also pins Go 1.23.11 and ORT 1.22.0.
Remaining work: fix Dockerfile codegen, bump Go/ORT per A5.3/A5.6.

### A5.2 Security consolidation (P0) — NOT STARTED (verified 2026-12-30)

One verifier, wired, verify-before-register:

- Wire the RSA-PSS verifier (`internal/security`) into `ModelManager`:
  verify signature *before* registering the model; on failure, nothing is
  retrievable. Add the regression test that would have caught the
  register-before-verify defect.
- Delete the dead ECDSA verifier in `internal/model/model.go` and correct
  the ten documentation sites that claim ECDSA verification.
- Decide the RSA key-size floor (2048 vs 3072; 3072 unless a deployed
  model-signing key is 2048-bit) and enforce it.

Acceptance: a model with a bad signature fails to load *and* is absent from
the registry afterward, proven by test; exactly one verifier exists in the
tree; docs match code.

**2026-12-30 status:** not started. `internal/model/model.go` still has the
dead ECDSA helper (runs only if `metadata["config"]` is supplied by tests,
after registration); `internal/security/verifier.go` RSA-PSS verifier is
still only called by its own test; no key-size floor enforced. Docs updated to
stop claiming production signature enforcement.

### A5.3 Post-quantum TLS readiness (P1) — NOT STARTED (verified 2026-12-30)

`go.mod` pins the 1.23 line, which keeps Go's post-quantum TLS defaults off:
the server does not negotiate `X25519MLKEM768`. Bump the go line to current
(1.27 at time of writing) so hybrid ML-KEM key exchange is on by default.
This is both hygiene and positioning: the CNSA 2.0 gate (2027-01-01) makes
PQ-ready TLS a checkbox regulated buyers ask about, and "PQ-ready edge
inference" is a differentiator no GPU-cloud reseller leads with.

Acceptance: a TLS handshake test against the built server negotiates
`X25519MLKEM768` (curveID 4588); `go test -race ./...` green on the new line.

**2026-12-30 status:** not started. `go.mod` still `go 1.23.0` /
`toolchain go1.23.11`; TLS config only sets MinVersion TLS1.2 with nil curve
preferences. No handshake test exists.

### A5.4 SECURITY.md correction (P1) — DONE 2026-12-30

The TLS files deleted in A3 were placeholders (139-byte cert containing
`randomtestservercertforblueprintdocsonly`), never usable keys. SECURITY.md's
"committed in 2026-05 and rotated" is wrong on both halves — the commit was
the 2025-07 initial commit, and nothing needed rotating. Correct the record
once the owner confirms no real key was ever deployed from those paths
outside the repo. History rewrite is cosmetic; skip it.

**2026-12-30 status:** corrected in `SECURITY.md` with the exact synthetic
markers, commit timeframe (2025-07 initial work), and no-rotation conclusion.
A `.gitleaks.toml` allowlist records the marker for the security workflow.
Owner still owns confirming no real key was ever deployed from those paths
outside the repo; history rewrite skipped as cosmetic.

### A5.5 Lint gating decision (P2) — DECIDED 2026-12-30

Decide whether push-to-master lint gates merges (with `--new-from-rev` so
pre-existing findings don't block). Record the decision here either way;
an undecided gate is how A5.1 happened.

**Decision:** keep golangci-lint v1.61.0 blocking on the full repo. The
pre-existing findings were cleared in Dec 2026 commits (a15eccc, 260a4e7,
70b8a5e) and CI is green; `--new-from-rev` is unnecessary unless a legacy
baseline returns. New findings must be fixed in the PR.

### A5.6 Vulnerability-research guardrails (added 2026-12-07) — NOT STARTED (verified 2026-12-30)

A review of 2025–26 inference-runtime and Go-crypto vulnerabilities
(ONNX Runtime parser CVEs, llama.cpp/GGUF flaws, Go TLS/x509 advisories,
multi-tenant inference attacks, registry poisoning) adds the following
items to A.5. The theme: model files are untrusted native-code inputs, and
the registry and tenant boundaries must hold even when a model is hostile.

- **ONNX Runtime floor ≥1.27.0, bumped monthly.** ORT read sparse-tensor
  external data during `Load()` without the path-containment check dense
  tensors already had (microsoft/onnxruntime#28408, first released in
  1.27.0).
  The external-data traversal family (CVE-2025-51480, CVE-2026-34447,
  CVE-2026-27489, CVE-2026-34445) and shape-inference bugs (a 255-byte
  model triggers a heap OOB read; a negative `num_scan_inputs` passes
  `onnx.checker`) mean "validate with the checker first" is not a defense.
  Pin ORT ≥1.27.0 and treat the monthly bump as part of the rebuild
  cadence below; kernel CVE fixes land in point releases (1.28.0, 1.30.1).
- **Model loading moves to an isolated worker process.** Untrusted models
  never load in the Go process: cgo/native parser memory bugs defeat Go's
  memory safety for every tenant. The worker runs under seccomp/cgroups
  with no egress and a read-only model directory; model paths are confined
  with `os.OpenRoot`; model size and node counts are capped pre-parse;
  the load path is fuzzed in CI. Acceptance: a malformed-model fuzz corpus
  cannot crash or escape the worker, and the Go gateway (which holds the
  secrets) survives worker death.
- **Registry immutability — verify the bytes you load.** Content-addressed
  objects (S3 versioning + Object Lock, object key = SHA-256); a signed
  manifest covers the whole model directory (weights, tokenizer, chat
  template, external data), not just the main file; the loader re-hashes
  the exact bytes it hands to the runtime. Add a regression test that
  swaps the object between verification and load and requires rejection —
  A5.2's verify-before-register is necessary but not sufficient if the
  registry can mutate underneath it.
- **gRPC reflection off in production; grpc-go ≥1.79.3.** Reflection plus
  path-based auth bypass (CVE-2026-33186, CVSS 9.1) turns a debug surface
  into an authorization hole. Authorize on the parsed method name, never
  on the raw path.
- **Go rebuild cadence on security releases.** Go's x509 trust store and
  denylist are baked into the binary (the Oct 2026 eMudhra CA compromise
  shipped as an in-code denylist in go1.27.3; the 1.23 line sits outside
  the fix window) — a stale binary is a stale trust store. Rebuild and
  redeploy on Go security releases; `CurvePreferences` stays nil so
  ML-KEM hybrid negotiation cannot be silently configured away; log and
  alert on the negotiated TLS group; `govulncheck` runs in CI.
- **Tenant isolation for inference state.** KV/prefix caches are
  HMAC-salted and tenant-namespaced, never shared across tenants by
  default (prefix-cache timing oracles reverse other tenants' prompts).
  No logprobs, embeddings, or logit-bias by default — they are a
  model-extraction surface (OWASP LLM10:2025); per-tenant quotas bound
  extraction attempts, and the signed usage receipts double as extraction
  telemetry.

**2026-12-30 status:** none of A5.6 is implemented: ORT is pinned 1.22.0 in
CI (`ci.yml`), `scripts/ort-version.txt`, and Dockerfile (floor ≥1.27.0);
model loading still runs in-process; registry is path/S3 objects without
signed directory manifests or re-hash-at-load; gRPC reflection is not enabled
and auth is absent (add auth + parsed-method authorization before enabling);
no `govulncheck` job; no tenant state/cache layer yet.

---

## Phase B — Market relevance (target: 8–10 weeks solo)

### B1. GGUF / llama.cpp backend (highest leverage)

New file: `internal/inference/gguf_engine.go` implementing the existing
`Engine` interface via Go llama.cpp bindings (evaluate `go-llama.cpp` options;
pick the one with prebuilt binaries to avoid CGo hell for users).

**Spike first (added 2026-12-07):** B1's risk is the binding, not the engine.
Timebox a 3-day evaluation spike with a build-matrix test (linux/amd64 +
linux/arm64, clean-machine build, static-ish binary story). Kill criterion:
if no binding passes the matrix in 3 days, do not sink Phase B into cgo —
ship a `llama-server` sidecar behind the same `Engine` interface instead
(process isolation, HTTP to localhost). The interface exists precisely so
this substitution is cheap; use it.

**Spike kill criteria — security (added 2026-12-07 vulnerability research):**
the binding choice is also a security decision; a binding that cannot meet
these fails the spike even if it passes the build matrix.

- llama.cpp pinned ≥b12658, with oss-security tracked for the no-CVE flaws
  (unbounded `general.alignment` overflow — bites 32-bit ARM edge targets —
  1 GiB caps, unchecked enum casts).
- The ggml RPC backend is compiled out or never started: it is an
  unauthenticated RCE surface (CVE-2026-137567 / GHSA-8fqh-8p37-cc5h,
  CVSS 9.8).
- The sidecar (if chosen) listens on loopback or a Unix socket only, and
  the Go gateway owns all auth — native server surfaces are never exposed
  directly.
- GGUF headers are pre-validated in Go before the native parser sees them;
  a malformed-model fuzz gate covers tokenizer, tensor, and multimodal
  metadata.
- Chat templates come from a fixed allowlist: model-supplied templates are
  code (SSTI → RCE, CVE-2024-34359 / CVE-2026-5760), and template bytes are
  part of the signed model manifest (A5.6).
- Hang-restart is proven against the `{5,2}` grammar DoS
  (CVE-2026-137057 hangs unauthenticated `/completion`).
- In-process cgo without worker isolation (A5.6) fails the spike: a GGUF
  parser bug must not take the gateway or other tenants with it.

Why first in Phase B: the edge-LLM world runs on GGUF. Without this, the
server speaks ONNX/TFLite while the market moved on. This is also where the
compressed-model thesis plugs in later.

Acceptance: serve a Q4_K_M 1B model; chat round-trip via the new API below;
documented memory footprint on a 4-vCPU box.

### B2. OpenAI-compatible API

Alongside the native API (don't break existing clients):

- `POST /v1/chat/completions` — streaming (SSE) and non-streaming
- `POST /v1/embeddings`
- `GET /v1/models`

Acceptance: the OpenAI Python SDK with `base_url` pointed at GoEdgeInfer
completes a chat and an embedding call unmodified. This is the ecosystem
compatibility that gets users (LangChain, Open WebUI, IDE plugins).

### B3. Real dynamic batching

Batches coalesce concurrent requests within a small window (10–50ms,
configurable) into one `session.Run` with batch dim; per-request latency SLO
config; falls back to immediate execution under low load.

Acceptance: benchmark — 8 concurrent clients show ≥4× throughput vs
sequential at p99 latency within SLO.

**Scope gate (added 2026-12-07):** fused batching only helps models with a
dynamic batch axis. Current tensors are preallocated from declared dimensions
with exact-size matching, so B3 requires dynamic-axis detection and tensor
rework — and pays off only for dynamic-axis models. The GGUF path gets
continuous batching from llama.cpp via B1, so B3's remaining scope is the
ONNX path. Gate: B3 starts only when a dynamic-axis model is actually in the
registry and someone is serving it; the acceptance benchmark must use one.
Until then, `PredictSequential` (A5) is the honest state and B3 waits —
building batching for models nobody runs is Phase B's easiest way to burn
three weeks.

### B4. Model registry UX

`goedgeinferctl` + API: `pull` from Hugging Face (GGUF) as well as S3;
SHA256 verify on download (reuse `internal/model`); `list-remote` unified.

### B5. Persistent queue → opt-in

BadgerDB task durability becomes a mode flag (`--queue-mode=realtime|durable`,
default realtime). Durable mode is for offline batch jobs, not the hot path.

### B6. Publish benchmarks

`docs/benchmarks.md`: tokens/sec, TTFT, peak RSS for reference models
(quantized 1B/3B GGUF, a small ONNX classifier) on reference hardware
(4-vCPU VPS, e.g. Hetzner CX32-class). Re-run on every release. This file is
marketing material — treat it accordingly.

### B-gate (kill criteria — the grindsquad lesson)

After B1+B2+B6, answer with measurements, not vibes:

1. Can it serve a quantized 1–3B GGUF model on a $6–12/mo CPU VPS at
   ≥10 tok/s? If no, the cost thesis fails — stop or pivot before Phase C.
2. Does the OpenAI-compat API actually work against 3+ real clients
   (SDK, Open WebUI, one IDE plugin)? If integration keeps breaking, the
   compatibility story is fiction.
3. **Cost gate (added 2026-12-07):** what is $/Mtok on reference hardware
   vs the GPU-cloud reference price for the same model class? The wedge is
   cost, not features — if the number isn't visibly better, the positioning
   page (C5) has nothing to say. Publish the comparison in B6 either way.
4. **External-user gate (added 2026-12-07):** ≥3 external users running
   B1+B2 self-hosted (not friends doing favors — people with a workload)
   before Phase C metering work begins. Metering built for zero users is
   speculative; three real deployments will also surface the integration
   bugs gate 2 can't.

If any gate fails, do not proceed to Phase C. Fix, narrow scope, or shelve.

---

## Platform position (added 2026-12-07)

GoEdgeInfer does not have to win as a standalone inference server. Its
strongest position is as the **inference data plane** in a verifiable-agent
platform: an agent gateway/sandbox (policy enforcement, isolated execution,
signed audit log) in front, GoEdgeInfer serving models behind it, and node
readiness attestation (nodeproof) proving a customer's edge nodes are fit
before inference is routed to them. Each layer sells the others: the gateway
needs a metered inference backend it can account for; GoEdgeInfer gains a
distribution channel that isn't "another OpenAI-compatible server."

Design consequences — cheap now, expensive later:

- **Metering emits evidence.** Usage records are signed receipts
  (Ed25519, hash-chained per tenant), not just rows in a database. A gateway
  or auditor can verify "this tenant consumed N tokens" without trusting
  our database. This changes C1's design, not its size.
- **Control plane / data plane split.** Registry, tenancy, billing, and
  policy are hostable by us; inference runs on customer hardware and
  *reports* usage up via signed receipts. The core model needs no hardware
  rental — rental appears only in the optional hosted tier (C4), and there
  it's CPU instances for quantized models, not a GPU fleet.
- **Node onboarding hook.** Accept a nodeproof-style readiness report at
  node registration; refuse or flag nodes that fail policy. Attestation
  becomes part of the product story, not an afterthought.

None of this changes Phase B's build order. It changes what B2/C1 must not
paint into a corner.

---

## Phase C — Revenue (target: 6–8 weeks solo)

Only after the B-gate passes.

### C1. Metering

Per-API-key usage accounting: tokens in/out, requests, compute-ms. SQLite by
default (single binary story), Postgres optional. `GET /v1/usage` per key.
This is the foundation everything else bills against.

**Design for reporting, not just counting (added 2026-12-07):** in the
control-plane/data-plane split, customer-run nodes report usage; they are
not trusted to count honestly, and we are not trusted to count for them.
Each node emits signed, hash-chained usage receipts (per Platform position);
the control plane verifies chains and bills from receipts. Server-side
counting remains as the hosted-tier path, feeding the same receipt format.
Building receipts first costs little; retrofitting them onto a counter
table costs a migration and a trust argument.

### C2. Billing: Stripe + BTCPay

- Stripe: metered subscriptions (hobby free tier with hard caps, pro,
  scale). Webhook → quota updates.
- BTCPay Server: self-hosted (can share existing infra), 0% processing fees,
  Bitcoin + Lightning. Price in USD, settle in BTC, convert on a schedule.
  Crypto is an *option* at checkout, not the only rail.
- Entitlement service: key → plan → quotas → rate limiter (extend existing
  middleware from global to per-key).

### C3. Multi-tenancy hardening

Per-tenant rate limits and quotas (extend `internal/middleware/rate_limit.go`
from global to per-key), model access scoping per tenant, audit log of
admin actions (RBAC test file exists — wire it to real audit output).

### C4. Hosted beta

Deploy on a cheap VPS; onboarding docs (key issuance → first call in
<10 min); public status page; uptime SLO stated plainly.

### C5. Positioning page

One page that says the wedge in one sentence, e.g.: "metered inference for
quantized small models on CPU-only edge hardware." Benchmarks from B6 are
the proof. Name decision happens here, not before (current name is fine for
GitHub, weak as a brand).

### C-gate

8 weeks after beta opens: ≥5 paying or firmly committed users? If no,
distribution is the problem, not the code — do not keep building features.
Either find the channel or shelve.

---

## Cross-cutting

- CI (`.github/workflows`): `go vet`, `go test -race ./...`, `gofmt -l`,
  golangci-lint, plus the no-private-keys check (A3). Block merges on red.
- Keep the single-binary story: no required external services for the
  self-hosted path (SQLite default, BadgerDB optional).
- Every phase ends with docs updated *in the same PR*. Doc drift is how
  Phase A started; don't re-create it.

## Estimates

Solo, focused work: A = 2–3 weeks (shipped), A.5 = ~1 week, B = 8–10 weeks,
C = 6–8 weeks → ~4–6 months to a revenue-capable beta. Out-of-pocket until
C4: ~$0 (domain + one VPS you likely already have). C4 adds ~$10–20/mo
infra. B1's binding spike is the estimate's main risk; the sidecar fallback
caps it at days, not weeks.
