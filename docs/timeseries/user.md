# Time Series — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23

Store numbers with a time and tags, and read them back as ranges or
aggregates. A metric is a named series, for example `cpu.usage`. Tags such as
`host=server1` separate the series of one metric.

## Prerequisites

- A server with time series turned on: `enabled: true` in the `timeseries`
  block of its configuration, or `QUICBAAS_TIMESERIES_ENABLED=true`.
- A login with the permission for each command, over gRPC:
  `timeseries:write_point`, `timeseries:write_batch`, `timeseries:query`,
  `timeseries:get_retention`, `timeseries:set_retention`,
  `timeseries:list_metrics` and `timeseries:delete_series`.
- The server's gRPC address. The commands do not work over the Unix socket.

## First run

```bash
# Write a point
quicbaas ts write --transport grpc --address kms.example.com:9443 --tls \
  --metric cpu.usage --value 75.5 --tags host=server1

# Read it back
quicbaas ts query --transport grpc --address kms.example.com:9443 --tls \
  --metric cpu.usage --start 2024-01-15T00:00:00Z --end 2030-01-01T00:00:00Z
```

Use your server's own gRPC port.

## Common tasks

Add the connection flags above to each command.

| Task | Command |
|---|---|
| Write many points | `quicbaas ts write-batch points.json` |
| Average per five minutes | `quicbaas ts query --metric cpu.usage --start ... --end ... --aggregation avg --interval 300` |
| Set the retention policy to 30 days | `quicbaas ts set-retention cpu.usage --duration 2592000 --resolution 60` |
| See the metrics | `quicbaas ts list-metrics` |
| Delete a time range | `quicbaas ts delete --metric cpu.usage --start ... --end ...` |

`delete` does not ask for confirmation. Give both `--start` and `--end`: only
one is an error and nothing is sent; with neither, it reports success and
deletes nothing. The [CLI page](cli.md) has every flag.

## Troubleshooting

| Message | Do this |
|---|---|
| `unsupported transport: unix` | Add `--transport grpc` and `--address` |
| `REST transport is not yet implemented` | Use `--transport grpc` |
| `is not yet implemented for MCP transport` | Use `--transport grpc` for `delete` and `list-metrics` |
| Permission denied | Ask for the permission of that command. REST and MCP use other names; see [the API page](api.md#permissions) |
