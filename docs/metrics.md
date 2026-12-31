# Metrics & Observability

> Verified against `pkg/metrics/*` and `internal/app/server.go` on 2026-12-30.

## Prometheus (`GET /metrics`, no auth, no rate limit)

Implemented metrics:

- `goedgeinfer_inference_requests_total{model_id}` — counter (incremented in
  HTTP `Predict`)
- `goedgeinfer_inference_duration_seconds{model_id}` — histogram
- `goedgeinfer_inference_errors_total{model_id}` — counter (defined; check
  handler increments on error paths — see handlers)
- `goedgeinfer_model_load_total{model_id,version,status}` — counter
- `goedgeinfer_model_load_duration_seconds{model_id,version}` — histogram
- `goedgeinfer_model_unload_total{model_id,version,status}` — counter
- `goedgeinfer_queue_depth` — gauge, set on worker submit from the persistent
  queue length (currently always-on queue, see `docs/persistence.md`)
- `goedgeinfer_tokens_in_total{api_key_id,model_id}` — **planned (C1), not
  implemented**
- `goedgeinfer_tokens_out_total{api_key_id,model_id}` — **planned (C1), not
  implemented**

System collectors (`goedgeinfer_cpu_usage_percent`,
`goedgeinfer_mem_usage_bytes`, `goedgeinfer_disk_usage_bytes`) are defined in
`pkg/metrics/sysmetrics.go`, but `RegisterSysMetrics()` is not currently
called from `internal/app` server wiring, so they are not exposed by the
default server. Wire the call or treat them as unavailable until fixed.

## Tracing

OpenTelemetry SDK is initialized in `internal/app.InitTracer` with a
`stdouttrace` exporter (pretty-printed spans to stdout) and `AlwaysSample`.
Spans are created in HTTP handlers (`API.Predict`, `API.BatchPredict`,
`API.Infer`), `ModelManager.LoadModel`/`UnloadModel`, and the worker loop.
There is no OTLP collector exporter wired and standard `OTEL_*` env vars do
not switch exporters; configuring a collector is future work.

## Health

`GET /health` — liveness probe (no auth, no rate limit).
`GET /api/v1/public/health` — same handler, but still requires the API key and
rate limit because it is inside the `/api/v1` middleware group.

## Logging / audit

Structured logs via zap/logrus. Audit events are log lines
(`logger.Info("audit", ...)` / `logging.Info("AUDIT", ...)`), not a durable
audit store.

## Benchmarks

`docs/benchmarks.md` (planned, B6): tokens/sec, TTFT, peak RSS for reference
models on reference hardware, re-run per release. Marketing-grade — keep it
honest. The file does not exist yet.
