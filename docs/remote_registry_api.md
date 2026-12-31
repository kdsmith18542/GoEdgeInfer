# Remote Registry Management API

> Updated 2026-12-30. The old `/delete_remote_model` and `/upload_remote_model`
> paths no longer exist. Current routes are under `/api/v1/mgmt/remote`.

Auth: `X-API-Key` header (or `api_key` query param) on every request, plus a
Bearer JWT when `jwt.enabled` is true (configured role/scope claims required).
When JWT is disabled, API key only. Rate limiting is process-wide.

## Delete remote model

- **POST** `/api/v1/mgmt/remote/delete`
- Body:
  ```json
  { "object_key": "model1.onnx" }
  ```
- Response:
  ```json
  { "status": "remote_model_deleted" }
  ```
- Irreversible. Uses the S3 settings loaded from `configs/config.yaml` /
  env at request time.

## Upload remote model

- **POST** `/api/v1/mgmt/remote/upload`
- Body:
  ```json
  { "local_path": "/tmp/model1.onnx", "object_key": "model1.onnx" }
  ```
- Response:
  ```json
  { "status": "remote_model_uploaded" }
  ```

See `docs/cache_and_registry_api.md` for listing and cache cleanup.
