# GoEdgeInfer Pipeline Configuration and Usage

> Verified against `internal/processing/pipeline.go` and `configs/config.yaml`; updated 2026-12-31.

The top-level `pipeline` list in `configs/config.yaml` defines pre/post
processing steps. Each step has a `type` and optional `params`.

## Example (illustrative post-processing chain)

```yaml
# Do not paste this whole chain into the shared pipeline list unless your model
# expects the same transformation on input AND output; see Usage behavior.
pipeline:
  - type: "normalize"
    params: {}
  - type: "softmax"
    params: {}
  - type: "apply_threshold"
    params:
      threshold: 0.7
  - type: "map_to_labels"
    params:
      labels: ["cat", "dog", "bird"]
```

## Supported steps

All steps operate on Go slices directly (the HTTP JSON path converts flat
arrays to `[]float32` before the worker pipeline runs).

- `normalize`: expects `[]float32`; divides each element by the maximum
  element (does **not** min-max normalize to [0,1]; returns input unchanged
  when max is 0). Mutates the input slice in place.
- `softmax`: expects `[]float32`; numerically stabilised softmax using max
  subtraction.
- `apply_threshold`: expects `[]float32`; converts to `[]int` (0/1) using
  `threshold` param (default `0.5` if omitted/untyped).
- `map_to_labels`: expects `[]int`; requires `labels` param as list of
  strings; maps out-of-range indexes to `""`.

Unsupported step types return an error from `Run`.

## Usage behavior

- `internal/app` builds one `Pipeline` from the config and passes it to the
  worker pool (unless config reload swaps it via `UpdatePipeline`).
- The worker runs that same pipeline on the input before `engine.Predict` and
  on the output after it. The default `configs/config.yaml` ships an empty
  pipeline (`pipeline: []`) so the default server does not type-error; the
  four-step example above is an output-chain illustration and must be tailored
  if used because the same list applies pre- and post-inference. Configure a
  pipeline appropriate for both directions (or leave it empty) and check the
  logs/tests.
- The HTTP `api.API.pipeline` field exists for the unused `Infer` handler, but
  `NewAPI` does not set it in server wiring; the worker pipeline is the active
  one for `/api/v1/infer`.

## Extending

Add a case in `Pipeline.Run` in `internal/processing/pipeline.go`, plus tests
in `internal/processing/pipeline_test.go`, and document it here.
