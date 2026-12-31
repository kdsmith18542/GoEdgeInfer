# Model Cache & Remote Registry API

> Updated 2026-12-30. Previous paths (`/remote_models`, `/cleanup_cache`) were
> stale pre-pivot routes. Current routes live under `/api/v1/mgmt/remote`.

All routes require the `X-API-Key` header (or `api_key` query parameter) and
are rate-limited process-wide. When `jwt.enabled` is true they also require a
Bearer JWT satisfying the configured claims (`RequireRole`/`RequireScope`);
`GET .../models` additionally checks that the JWT role is `admin` or `ops`.
When JWT is disabled they are protected by the API key alone. Mutating routes
(`cleanup`, `delete`, `upload`) require the JWT role to be `admin` or `ops`
when JWT is enabled and write an audit entry.

## List remote models

- **GET** `/api/v1/mgmt/remote/models`
- Response:
  ```json
  { "remote_models": ["model1.onnx", "model2.onnx"] }
  ```
- Lists objects from the configured S3/MinIO bucket (`s3.*` in
  `configs/config.yaml`).

## Clean up local model cache

- **POST** `/api/v1/mgmt/remote/cleanup`
- Body:
  ```json
  { "cache_dir": "/tmp", "keep": ["/tmp/model1.onnx", "/tmp/model2.onnx"] }
  ```
- Response:
  ```json
  { "status": "cache_cleaned" }
  ```
- Deletes regular files in `cache_dir` (absolute path required) that are not
  in `keep`; subdirectories are skipped and paths are normalized from the
  filesystem root so `..` cannot escape the cleaned directory.

## Delete / upload remote model

- **POST** `/api/v1/mgmt/remote/delete` — body `{"object_key":"..."}`;
  irreversible; response `{"status":"remote_model_deleted"}`.
- **POST** `/api/v1/mgmt/remote/upload` — body
  `{"local_path":"/path","object_key":"..."}`; response
  `{"status":"remote_model_uploaded"}`.

See `docs/API.md` and `docs/remote_registry_api.md` for details.
