# Observability — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Packages, metric families, configuration and limits.

## Packages

| Package | Holds |
|---|---|
| `pkg/util/metrics` | The registry that `GET /api/v1/metrics/` serves |
| `pkg/metrics` | A second registry; no route serves it |
| `pkg/logger` | The go-qrdb logger, re-exported |
| `pkg/tracing` | OpenTelemetry helpers; nothing in the server or the CLI uses them |
| `pkg/api/rest` | The health and metrics handlers |
| `sdk/go/client/health` | The Go health client |

A metric that operators must see is registered in `pkg/util/metrics`.

## Metric families

The endpoint also serves the Go runtime and process collectors. A family can be
missing until its component is used. Families with the same prefix are grouped.

### Requests

| Family | Labels |
|---|---|
| `quicbaas_http_requests_total` | `method`, `path`, `status` |
| `quicbaas_http_request_duration_seconds` | `method`, `path` |
| `quicbaas_http_requests_in_flight` | none |
| `quicbaas_routing_rest_requests_total` | `shard_id`, `entity_type`, `operation` |
| `quicbaas_grpc_requests_total` | `method`, `status` |
| `quicbaas_grpc_request_duration_seconds` | `method` |
| `quicbaas_grpc_active_streams` | none |
| `quicbaas_grpc_batch_size` | `operation` |
| `quicbaas_grpc_consistency_level_total` | `level` |
| `quicbaas_grpc_stream_batch_*` | `shard`, `status` |
| `quicbaas_service_*` | `operation`, `status`, `level`, `error_type` |

`path` is the route pattern, not the requested URL. A request that matches no
route has the path `unmatched`.

### Components

| Prefix | Component |
|---|---|
| `quicbaas_backup_*` | Backup and restore |
| `quicbaas_crypto_*`, `quicbaas_aead_safety_*` | Encryption |
| `quicbaas_kms_*` | Key management |
| `quicbaas_secrets_*`, `quicbaas_dynamic_secrets_*`, `quicbaas_lease_*` | Secrets and leases |
| `quicbaas_vector_*`, `quicbaas_embeddings_*` | Vector search and embeddings |
| `quicbaas_sdlc_worker_image_*` | Worker image refresh |

The backup error counter is `quicbaas_backup_backup_errors_total`, with
`backup` twice.

### Labels that grow

`key_id`, `namespace` and `entity_type` have no upper limit. Drop or
aggregate them in the scraper when a deployment has many.

### Example queries

```promql
# Requests per second by route
sum by (path) (rate(quicbaas_http_requests_total[5m]))

# 99th percentile latency by route
histogram_quantile(0.99,
  sum by (le, path) (rate(quicbaas_http_request_duration_seconds_bucket[5m])))

# Share of requests that failed on the server
sum(rate(quicbaas_http_requests_total{status=~"5.."}[5m]))
  / sum(rate(quicbaas_http_requests_total[5m]))
```

### Metrics that are not served

- Everything in `pkg/metrics`: `quicbaas_objectstorage_*`,
  `quicbaas_parameters_*`, the per-tenant vector metrics, orchestration, and
  `quicbaas_request_duration_seconds`.
- `quicbaas_ha_*` and `quicbaas_multidc_*`: the server does not start the
  managers that record them.
- `quicbaas_rest_api_*`, `quicbaas_encryption_*` and
  `quicbaas_iam_cache_sync_*`: the code defines them and nothing in the server
  records them.
- `quicbaas_grpc_interceptor_*`: recorded only on the Unix socket of a server
  with REST, gRPC and MCP all off, which has no metrics route. Beside a metrics
  route only `quicbaas_grpc_interceptor_active_streams` appears, always 0.
- Raft, storage engine, cache, rebalance and upgrade metrics under
  `quicbaas_`: no code records them. The files in `deployments/grafana` still
  name some of them.

## Alerting

The alert rules are `deployments/prometheus/alerts.yml`. Load the file through
`rule_files` in `prometheus.yml`; it selects nodes scraped as job `quicbaas`, and
its host memory and disk rules need `node_exporter` on the same hosts. The
[production checklist](../deployment/production-checklist.md#53-recommended-alert-thresholds)
lists each alert with its threshold, and has a scrape configuration with
credentials.

## Logging configuration

| Key | Default | Values the server starts with |
|---|---|---|
| `logging.level` | `info` | `debug`, `info`, `warn`, `error` |
| `logging.format` | `json` | `json`, `console` |
| `logging.output` | `stdout` | `stdout` |
| `logging.file` | `./quicbaas.log` | not used; pass `--log-file` |

The environment names are `QUICBAAS_LOGGING_LEVEL`, `QUICBAAS_LOGGING_FORMAT`
and `QUICBAAS_LOGGING_OUTPUT`.

- `--log-file` sets the output to that file. The file is created with mode
  0600 and appended to.
- `logging.output: file` without `--log-file` stops the start with an error,
  because the server does not pass `logging.file` to the logger.
- `logging.format: text` passes the configuration check, but the logger refuses
  it.
- Each record has the time, level, source position and message. The logger
  redacts nothing: never put a secret into a log field.

`metrics.enabled` and `metrics.advanced_enabled` exist in the configuration and
no code reads them. The metrics route is always on with the REST API.

## Tracing

`quicbaas` sets up a trace provider only with the `otel` build tag; see
[cli.md](cli.md). The REST tracing middleware also needs the tag, and
`quicbaasd` never sets a provider, so the server exports no traces. The code
reads no `OTEL_*` variable. The command line tool has no setting for sampling or
for TLS to the collector; `pkg/tracing` has both, and nothing uses it.

## Readiness

| Reason in the answer | Meaning |
|---|---|
| `service not initialized` | The service is not built yet |
| `no raft shards available` | The topology has no shard |
| `shard has no SDK client available` | A shard cannot be reached |
| `shard state check failed` | A shard did not answer |
| `shard has no leader elected` | A shard waits for an election |

A standalone node, and a node without a go-qrdb client, is always ready.
