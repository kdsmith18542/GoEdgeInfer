# GoEdgeInfer ONNX Runtime Refactor Plan (historical)

> Status review 2026-12-30: this note predates the shipped ONNX engine
> changes (A1/A4/A6). The current implementation in `onnx_runtime.go` uses
> `ort.NewAdvancedSession` with a per-model `sessionSlot` pool, explicit
> dtype-aware tensor creation, and multi-input support, and is pinned to
> `github.com/yalue/onnxruntime_go v1.21.0`. The "latest API" TODOs below
> are not a current work item; re-verify against the pinned module version
> (and plan.md A5.6's ORT ≥1.27 floor) before considering any refactor.

## Original notes (kept for history)

This file tracked proposed changes to align the ONNX inference engine with a
newer `github.com/yalue/onnxruntime_go` API.

### Proposed refactor steps (superseded)

1. **Session creation** — evaluate `ort.NewSessionBuilder()` vs the current
   `ort.NewAdvancedSession` usage; replace direct calls only if the pinned
   module version requires it.
2. **Tensor creation** — current code already creates tensors per declared
   dtype via `newInputTensor`/`newOutputTensor` and fills them per request.
3. **Inference run** — current pool checks out an exclusive session+tensor
   set and calls `session.Run()`.
4. **Input/output names and shapes** — read via `ort.GetInputOutputInfo`.
5. **Error handling and cleanup** — slots destroy sessions/tensors on unload
   and close.

### References

- [onnxruntime_go README](https://github.com/yalue/onnxruntime)
- [test_onnx_integration.go](../../scripts/test_onnx_integration.go)
- [GoEdgeInfer.md](../../GoEdgeInfer.md)
