# Development

## Layout

| Path | Contents |
|---|---|
| `cmd/edgegateway` | Model-aware OpenAI-compatible edge proxy executable (pure Go) |
| `cmd/schemaeval` | JSONL tool-calling eval harness against llama-server (pure Go) |
| `cmd/goedgeinferctl` | CLI for the HTTP API (pure-Go binary) |
| `cmd/main.go`, `internal/app`, `internal/api`, `internal/grpcapi` | Pre-pivot HTTP/gRPC server |
| `internal/schema` | Schema adaptation, tool-call parser, JSON Schema-subset validation, tool selection |
| `internal/gateway` | Proxy strategies, validation/repair, streaming, tool loop, grounding, MCP |
| `internal/inference`, `internal/worker`, `internal/model` | ONNX Runtime/TFLite engines, worker pool, model registry and integrity checks |
| `internal/` (other packages) | Config, middleware, persistence, processing, security |
| `proto` | gRPC protobuf definition; `*.pb.go` is generated and not committed |
| `scripts/` | Eval cases, catalog generator, ONNX test-model script and conformance gate |
| `docs/` | Public documentation; `internal-docs/` is gitignored local notes |

## Building and testing

Go 1.27.5 is pinned in `go.mod`. The pivot packages need no Python beyond
the conformance script (Python 3 standard library) and the ONNX test-model
generator (`onnx` and `numpy`).

```sh
gofmt -l .
go vet ./...
go test -race ./...
```

`go vet ./...` and the full test suite need protobuf code generated first:

```sh
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.6
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1
# protoc 21.12+ on PATH
go generate ./proto/
```

The generated files are gitignored. A C compiler and `CGO_ENABLED=1` are
needed because `onnxruntime_go` uses cgo even though it loads the ONNX Runtime
shared library at runtime. On Windows, see [Windows x64 setup](#windows-x64-setup).

The pure-Go pivot packages can be tested without ONNX Runtime (the
`cmd/goedgeinferctl` test build still needs cgo because it imports the API
router):

```sh
go test ./internal/schema ./internal/gateway ./cmd/schemaeval ./cmd/edgegateway ./cmd/goedgeinferctl
```

Full server tests need ONNX Runtime (version in `scripts/ort-version.txt`,
currently 1.32.0; `ORT_LIB_PATH` points at `libonnxruntime.so` on Linux,
`libonnxruntime.dylib` on macOS or `onnxruntime.dll` on Windows) and the test
model:

```sh
python3 -m venv /tmp/onnx-venv
/tmp/onnx-venv/bin/python -m pip install onnx==1.17.0 numpy
/tmp/onnx-venv/bin/python scripts/create_test_model.py
ORT_LIB_PATH=/path/to/libonnxruntime.so go test -race -timeout 15m ./...
```

Tests that create an ONNX engine skip when the shared library is missing, but
some server construction tests expect the engine to initialise, so the full
suite requires the library. CI installs ONNX Runtime and generates the test
model for the Linux x64, Linux ARM64 and Windows x64 jobs, and the nightly
Apple silicon job does the same for osx-arm64.

Subprocess model-worker isolation (`execution_provider.isolation: subprocess`)
passes protocol pipes on file descriptors 3/4 and is Unix-only; on Windows the
engine returns an explicit unsupported error and its spawn-dependent tests are
skipped.

### Windows x64 setup

The full race suite runs natively on Windows x64:

1. Install MinGW-w64 GCC (for example winlibs `x86_64-posix-seh-ucrt`) and put
   its `bin` directory on `PATH`. With `gcc` available Go enables cgo on Windows
   (`go env CGO_ENABLED` prints `1`).
2. Download protoc 21.12 (`protoc-21.12-win64.zip`), extract it, add its `bin`
   directory to `PATH`, then run the `go install` and `go generate ./proto/`
   commands above.
3. Download ONNX Runtime 1.32.0 (`onnxruntime-win-x64-1.32.0.zip`) and extract
   it; set `ORT_LIB_PATH` to the full path of
   `onnxruntime-win-x64-1.32.0\lib\onnxruntime.dll`.
4. Use Python 3.12 for the test-model venv: onnx 1.17.0 has no Python 3.13+
   wheels.

```powershell
python -m venv "$env:TEMP\onnx-venv"
& "$env:TEMP\onnx-venv\Scripts\python.exe" -m pip install onnx==1.17.0 numpy
& "$env:TEMP\onnx-venv\Scripts\python.exe" scripts\create_test_model.py
$env:ORT_LIB_PATH = "C:\path\to\onnxruntime-win-x64-1.32.0\lib\onnxruntime.dll"
go test -race -timeout 15m ./...
```

The conformance gate also runs from Git Bash (`bash scripts/ci-conformance.sh`)
with `python` on `PATH`.

## Conformance gate

`scripts/ci-conformance.sh` drives the real `edgegateway` and `schemaeval`
binaries against a deterministic mock OpenAI-compatible upstream (Python 3
standard library only, no real model or network). It runs on Linux, macOS and
Windows (Git Bash, which normalizes Windows paths with `cygpath`):

```sh
GOEDGEINFER_GATE_OUT=artifacts/ci-gate bash scripts/ci-conformance.sh
```

If `GOEDGEINFER_BIN_DIR` is unset it builds `edgegateway` and `schemaeval` into
a temporary directory. It checks:

- `edgegateway` `/healthz`, `/v1/models` passthrough, validated tool-call
  execution loop with the allowlisted `echo` builtin, and `/mcp` initialize
  plus `tools/list`;
- `schemaeval` native raw pass, native repair after a wrong argument
  (`native-repair`, two attempts), and rejection of a non-tool answer with
  exit 1.

Output goes to `artifacts/ci-gate` by default: `cases.json`, `summary.json`
and `edgegateway.log`. The `cases.json` file is platform-independent and is
compared across Linux x64, Linux ARM64, macOS Intel and Windows x64, and again
for the packaged binaries replayed on each of those platforms.

## Continuous integration

`.github/workflows/ci.yml` runs on pushes to `master` and pull requests:

| Job | What it checks |
|---|---|
| `test` | Generates protobuf code; `gofmt`, `go vet`, private-key checks; `govulncheck v1.11.0` on Linux x64; full race tests with ONNX Runtime and test model on Linux x64/ARM64 and Windows x64; pivot package tests on macOS Intel (race); builds and smoke-tests the pure-Go pivot tools; uploads platform status |
| `conformance` | Builds the pure-Go tools and runs the real-binary conformance gate on Linux x64, Linux ARM64, macOS Intel and Windows x64; uploads `cases.json`/`summary.json` |
| `package` | Cross-compiles the three pure-Go tools for Linux x64/ARM64, macOS x64/ARM64 and Windows x64/ARM64; checks archive contents, smoke-tests the packaged Linux tools and writes per-archive `.sha256` plus `SHA256SUMS` |
| `cross_verify` | Verifies package checksums, requires identical conformance cases across the four gate platforms, runs the packaged binaries on Linux x64/ARM64, macOS Intel and Windows, and replays the conformance gate with the packaged binaries on each of them |
| `coverage` | Requires every platform test status, all four conformance gates, all six release archives and checksum verification; writes a coverage table to the step summary |
| `checks` | Final required-check gate (matching the existing branch-protection name) that fails unless `test`, `conformance`, `package`, `cross_verify` and `coverage` all succeeded |

`.github/workflows/apple-silicon.yml` runs the full race test suite with ONNX
Runtime (osx-arm64), the pure-Go builds and the conformance gate on an Apple
silicon Mac nightly.
`.github/workflows/security.yml` (gitleaks, private-key checks) and
`.github/workflows/codeql.yml` remain separate. The CI and nightly workflows
use the allowed Actions pinned to full commit SHAs; Dependabot keeps them
current.

## Packages and release archives

The package job builds pure-Go archives for six targets:

```text
goedgeinfer-tools_<12-char-sha>_linux-amd64.tar.gz
goedgeinfer-tools_<12-char-sha>_linux-arm64.tar.gz
goedgeinfer-tools_<12-char-sha>_macos-amd64.tar.gz
goedgeinfer-tools_<12-char-sha>_macos-arm64.tar.gz
goedgeinfer-tools_<12-char-sha>_windows-amd64.tar.gz
goedgeinfer-tools_<12-char-sha>_windows-arm64.tar.gz
```

Each archive contains `edgegateway`, `schemaeval`, `goedgeinferctl` (with
`.exe` on Windows), `README.md` and `LICENSE`, and each has a `.sha256` file
beside it plus a combined `SHA256SUMS` in the CI artifact. GoEdgeInfer has no
in-tree version source yet, so archives are named by the commit SHA rather
than a version number.

The archives deliberately do **not** include the ONNX/TFLite server binary:
it needs cgo plus a matching ONNX Runtime shared library on the target and is
not part of the current pivot packaging. The CUDA `Dockerfile` is not built in
CI (it needs a Docker host with CUDA base images and has not been verified
there).

## Releases

`.github/workflows/release.yml` creates GitHub releases manually and only
publishes the archives built and tested by CI for the newest push to
`master`. There are no tagged releases yet.

1. Merge the release state to `master` and wait for CI to pass.
2. Rehearse; this checks the CI run, package set, checksums, binaries, notes
   and that the tag is free, and publishes nothing:

   ```sh
   gh workflow run release.yml -f version=0.1.0
   ```

3. Publish the same version:

   ```sh
   gh workflow run release.yml -f version=0.1.0 -f publish=true
   ```

The version input must be a semantic version (`0.1.0` or a suffix such as
`-rc.1`) and must not already be tagged. Because the repository has no
in-tree version source, the workflow uses it as the release title and tag
`v<version>` while the archives keep the commit-SHA names from CI. If `HEAD`
already has tags, one of them must be `v<version>`. A suffix marks the release
as a pre-release.

## Limitations

- CI runs full ONNX Runtime package tests on Linux x64, Linux ARM64 and
  Windows x64, and nightly on Apple silicon (osx-arm64). macOS Intel runs the
  pure-Go pivot test set and packaging; there is no ONNX Runtime x64 macOS
  asset in the pinned 1.32.0 release.
- Subprocess model-worker isolation is Unix-only: Windows returns an explicit
  unsupported error because the worker protocol relies on inherited file
  descriptors 3/4.
- No real model, `llama-server`, GPU/CUDA path or Docker image is exercised in
  CI. The conformance gate uses a deterministic mock upstream and `schemaeval`
  sample fixtures.
- TFLite cgo builds (`-tags tflite`), the CUDA `Dockerfile`, process-isolation
  hardening beyond the documented flags and kernel-level sandboxing are not
  covered by CI.
- Platform CI runs are only as good as the runner architectures: Linux x64
  and ARM64, macOS Intel in PR CI, Apple silicon nightly, and Windows x64.
  Windows ARM64 and macOS ARM64 are cross-compiled packages; the macOS ARM64
  tools are built and gated from source nightly, but neither arm64 archive is
  executed natively in CI.
