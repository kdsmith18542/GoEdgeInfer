# Governance

GoEdgeInfer is a free MIT-licensed, footprint-first FOSS inference gateway for
structured output and tool calling on small edge models. This document covers
project scope, decision-making, contributions, security, releases, and model
licensing.

## Scope and non-goals

The project focuses on reliable schema-guided tool calling for small quantized
models on edge CPUs (default Qwen3.5-0.8B + SmolLM2-135M; compact LFM3-1.7B),
with a model-aware gateway, allowlisted tool loop, validation/repair, grounding
checks, and a reproducible eval harness.

Explicit non-goals: billing, payments, metering, quotas-as-billing, signed
usage receipts, verifiable-agent/platform attestation, P2P/consumer desktop,
model kernels or llama.cpp bindings, proof/replay systems, GPU cluster
orchestration, and releasing GPUs/4 GB footprints as defaults.

## Maintainership and decisions

- GoEdgeInfer is currently solo-maintained (best-effort). There is no
  formal foundation or voting body yet.
- All changes land on `master` through pull requests. Branch protection
  requires `checks`, `secret-scan`, and `Analyze Go`; direct pushes are
  disabled.
- Decisions are recorded in public `plan.md`, `docs/roadmap.md`, and
  `docs/gateway.md`. Private planning/benchmark notes live in gitignored
  `internal-docs/` and are not required to build or use the project.
- Performance, footprint, and accuracy claims should link to reproducible eval
  cases, commands, and measured conditions (threads, context, RSS, thermal
  guard). Unmeasured claims are treated as hypotheses.
- Breaking changes and known gaps are documented in the PR and relevant docs
  before merge.

## Contributions

- Issues and pull requests are welcome. Report suspected vulnerabilities
  privately as described in `SECURITY.md`, not in public issues/PRs.
- PRs should keep `gofmt`, `go vet ./...`, and `go test -race ./...` green
  (plus `golangci-lint` locally where available); add tests and docs when
  behavior changes.
- Contributions must stay within the FOSS scope above and must not add
  billing/metering/platform-ecosystem code.
- Do not commit secrets, private keys, model weights, or benchmark artifacts
  that cannot be redistributed. Local model files and private notes are
  gitignored.
- Local CPU experiments should respect a thermal ceiling (our runs use the
  private `internal-docs/ops/thermal-guard.sh` at 78 °C and 2 CPU threads) and
  report honest RSS/footprint numbers including runtime overhead.

## Releases and versioning

- GoEdgeInfer is pre-1.0: there are no tagged releases yet, and security fixes
  apply to the latest `master` commit only (`SECURITY.md`).
- When tagging begins, releases will use semantic versioning with concise
  release notes, compatibility notes, and any model-license caveats. Container
  images require build verification on a Docker host before being advertised.
- `scripts/ort-version.txt` is the pinned ONNX Runtime version source (must
  stay aligned with CI/Dockerfile; ≥1.27.0 floor). Go is pinned in `go.mod`.

## Security and dependency governance

- Vulnerability reports use GitHub private advisories; see `SECURITY.md`.
- CI runs `gofmt`, `go vet`, `go test -race` on Linux x64, Linux ARM64 and
  Windows x64 (pivot packages with race on macOS Intel; the full race suite
  nightly on Apple silicon), pinned `govulncheck v1.11.0`, private-key checks,
  a real-binary conformance gate on Linux x64/ARM64, macOS and Windows, and
  cross-platform package verification; `security.yml` runs gitleaks (working
  tree + history) and `codeql.yml` runs CodeQL (push/PR plus weekly).
  Dependabot alerts and automated dependency updates are enabled; alerts are
  reviewed and resolved via dependency bumps (0 open alerts as of 2026-12-31).
- Runtime secrets and signing private keys must come from environment variables
  or a vault, never the repository. `configs/config.yaml` contains development
  placeholders only.
- Model integrity supports RSA-PSS SHA-256 signatures (≥3072-bit key) over
  `<path>.sig` or signed model-directory `manifest.json` + `manifest.json.sig`,
  with an optional `signature_verification.require_manifest` mode.
- Model execution supports opt-in process isolation
  (`execution_provider.isolation: subprocess`, Unix only) with child hardening
  and crash containment; Windows reports an explicit unsupported error.
  Remaining A5.6 items before exposing untrusted model uploads: Docker image
  build verification on a Docker host and stronger kernel-level sandboxing
  (namespaces/seccomp/Landlock).

## Model and license governance

- Model weights are not distributed in this repository; local models live
  under gitignored `internal-docs/models/`.
- Model choices document license constraints (for example, LFM Open License
  revenue threshold) and footprint assumptions in `README.md` and `plan.md`.
  Do not add weights whose license cannot be redistributed in downstream
  images/binaries without explicit notes.

## Code of conduct and governance changes

Be respectful and constructive; harassment or abusive behavior is not
tolerated. The maintainer may moderate issues/PRs and restrict participation to
protect contributors. Report conduct or security concerns privately through the
security advisory link in `SECURITY.md`.

Changes to this document follow the normal pull-request process and require
maintainer approval.
