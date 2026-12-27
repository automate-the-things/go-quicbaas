# Observability — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Feature folder: `docs/observability/`.

**No dedicated command group.** There is no `quicbaas health`, no
`quicbaas metrics` and no `quicbaas logs` verb.

Observability surfaces at the CLI in two other shapes.

## Root persistent flags that control logging

Declared on the root command, so they apply to every command:

| Flag | Type | Default | Description |
|---|---|---|---|
| `--log-level` | string | `info` | `trace`, `debug`, `info`, `warn`, `error`, `fatal`, `panic` |
| `--log-file` | string | none | Path to append to; default is stderr for `quicbaas`, stdout for `quicbaasd` |

`quicbaasd` carries the same two flags. The log file is appended to, so you can
`tail -f` it.

```bash
quicbaas --log-level debug iam user list
quicbaasd start --log-level debug --log-file /var/log/quicbaas/quicbaasd.log
```

## Root persistent flags that control tracing

These flags are on `quicbaas` only.

Tracing needs the `otel` build tag; a binary without it compiles
`cmd/quicbaas/tracing_no_otel.go`, a no-op that ignores these settings. Each
setting is read through viper, so a flag beats its environment variable, which
beats the config-file key, which beats the default:

| Flag | Environment | Config key | Default |
|---|---|---|---|
| `--tracing-enabled` | `QUICBAAS_TRACING_ENABLED` | `tracing.enabled` | `false` |
| `--tracing-exporter` | `QUICBAAS_TRACING_EXPORTER` | `tracing.exporter` | `stdout`; the other value is `otlpgrpc` |
| `--otlp-endpoint` | `QUICBAAS_OTLP_ENDPOINT` | `tracing.otlp_endpoint` | `localhost:4317` |
| `--tracing-service-name` | `QUICBAAS_TRACING_SERVICE_NAME` | `tracing.service_name` | `quicbaas` |

```bash
quicbaas --tracing-enabled --tracing-exporter otlpgrpc \
  --otlp-endpoint collector.example.com:4317 iam user list
```

## Reading health from the command line

Use `curl` against the unauthenticated probes on the REST port (default
`8443`):

```bash
curl -fsS https://quicbaas.example.com:8443/api/v1/health
curl -fsS https://quicbaas.example.com:8443/api/v1/health/live
curl -fsS https://quicbaas.example.com:8443/api/v1/health/ready
```

`-f` makes `curl` exit non-zero on a status of 400 or above, which is what a supervisor script
wants. Do not use liveness where you mean readiness: a sealed or bootstrapping
server is **live and not ready**, and probing the wrong one restarts a process
that was about to come up.

Health is also reachable as public MCP tools (`qrdb_health`,
`quicbaas_liveness`, `quicbaas_readiness`) with no token, which is the route to
use from an MCP client:

```bash
quicbaas mcp call quicbaas_readiness
```

## Verbs in other groups that report state

These are not observability commands, but they are what an operator reaches for
next:

```bash
quicbaas cluster status         # membership and leadership
quicbaas scheduler status       # whether this node runs the timetable
quicbaas cache stats            # cache hit rate and evictions
quicbaas msg dedup-stats <ch>   # messaging deduplication counters
```

Each is documented in its own feature's `cli.md`.
