# Time Series — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23

## Code map

| Part | Place |
|---|---|
| Service | `pkg/service/quicbaas.go` (type `timeSeriesService`) and the files `timeseries_*.go` beside it |
| Start of the service and its storage | `pkg/server/lifecycle_timeseries.go`, `pkg/server/node_timeseries_storage.go` |
| Configuration | `pkg/config/timeseries_config.go` |
| Command | `cmd/quicbaas/timeseries.go` |
| SDK client | `sdk/go/client/timeseries` |

The build tags `timeseries` and `qrdb_ts` compile the feature and its engine.
`make build` sets both unless `WITH_TIMESERIES=0`. Without them, the command
answers that the feature is not enabled in this build.

## Configuration

Block `timeseries` of the server configuration:

| Key | Default | Effect |
|---|---|---|
| `enabled` | `false`; environment variable `QUICBAAS_TIMESERIES_ENABLED` | Starts the service |
| `shard_id` | the platform shard | The shard for point and batch writes. Must not be zero when the feature is on |
| `storage_path` | empty | None: no code reads it |
| `retention.default_days` | `30` | None: no code reads it |
| `retention.check_interval` | `1h` | None: no code reads it |
| `query.max_points` | `100000` | None: no code reads it |
| `query.default_limit` | `10000` | None: no code reads it |
| `aggregation.buffer_size` | `1000` | None: no code reads it |

## Retention

A retention policy belongs to one metric and has three values: `duration` (how
long to keep data; zero keeps it for ever), `resolution` (the downsampling
interval; zero means none) and `aggregation` (the downsampling function). This
project stores and returns the policy. It has no background job that deletes
old points; the policy's effect is go-qrdb's.

## Tests

`make integration-test-timeseries` runs the tests in
`test/integration/timeseries`.
