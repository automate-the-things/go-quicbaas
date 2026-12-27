# Observability — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Logging and tracing flags, and how to read health from a shell.

There is no `quicbaas health`, `quicbaas metrics` or `quicbaas logs` verb.

## Logging flags

`quicbaas` and `quicbaasd` have the same two flags on every command:

| Flag | Type | Default | Description |
|---|---|---|---|
| `--log-level` | string | `info` | Lowest level that is written |
| `--log-file` | string | none | File to append to. Without it `quicbaas` writes to stderr and `quicbaasd` to stdout |

`quicbaas` accepts `trace`, `debug`, `info`, `warn`, `error`, `fatal` and
`panic`. The help text of `quicbaasd` lists the same levels, but the server
starts only with `debug`, `info`, `warn` or `error`.

```bash
quicbaas --log-level debug cluster status
quicbaasd start --log-level debug --log-file /var/log/quicbaas/quicbaasd.log
```

`quicbaasd` stops with `Failed to initialize logger` when it cannot open the
file.

## Tracing flags

These flags belong to `quicbaas` only. They work in a binary built with the
`otel` build tag. The project's build targets do not set that tag, and without
it the flags are accepted and do nothing.

A flag wins over its environment variable, which wins over the configuration
key, which wins over the default:

| Flag | Environment | Config key | Default |
|---|---|---|---|
| `--tracing-enabled` | `QUICBAAS_TRACING_ENABLED` | `tracing.enabled` | `false` |
| `--tracing-exporter` | `QUICBAAS_TRACING_EXPORTER` | `tracing.exporter` | `stdout` (or `otlpgrpc`) |
| `--otlp-endpoint` | `QUICBAAS_OTLP_ENDPOINT` | `tracing.otlp_endpoint` | `localhost:4317` |
| `--tracing-service-name` | `QUICBAAS_TRACING_SERVICE_NAME` | `tracing.service_name` | `quicbaas` |

Any exporter value other than `otlpgrpc` means `stdout`. The connection to the
collector does not use TLS.

```bash
quicbaas --tracing-enabled --tracing-exporter otlpgrpc \
  --otlp-endpoint localhost:4317 cluster status
```

## Read health

The probes need no login:

```bash
curl -fsS https://quicbaas.example.com:8443/api/v1/health
curl -fsS https://quicbaas.example.com:8443/api/v1/health/live
curl -fsS https://quicbaas.example.com:8443/api/v1/health/ready
```

`-f` makes `curl` exit non-zero when the answer is an error. Over MCP:

```bash
quicbaas mcp call quicbaas_readiness
```

## Related commands

```bash
quicbaas cluster status            # nodes and leaders
quicbaas barrier status            # sealed or unsealed
quicbaas scheduler status          # state of the job scheduler
quicbaas msg dedup-stats orders    # deduplication counters of one channel
```

Each has its own page: [cluster](../cluster/cli.md),
[barrier](../barrier/cli.md), [scheduler](../scheduler/cli.md).
