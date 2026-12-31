# Time Series — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23

`quicbaas timeseries` (alias `ts`) writes, reads and deletes time-series data.

## Connection

Give `--transport grpc` and the server's `--address` with every command. The
global default is the Unix socket, which these commands refuse.

| `--transport` | Result |
|---|---|
| `grpc` | All commands work |
| `mcp` | All commands except `delete` and `list-metrics` |
| `rest`, `quic`, `unix`, `embedded` | Refused |

Flags of the group: `--output` (`table`, `json`, `yaml`, `raw`; default
`table`; `yaml` and `raw` print the same text as `table`), `--tls`, `--tls-ca`, `--tls-cert`, `--tls-key`, `--max-retries`
(default 3) and `--retry-backoff` (default `100ms`). The examples below leave
out `--transport` and `--address`.

## write

Write one point. `--metric` and `--value` are required.

| Flag | Meaning |
|---|---|
| `--metric` | Metric name |
| `--value` | Value, a floating-point number |
| `--tags` | Tags, `key=value` pairs separated by commas |
| `--timestamp` | RFC 3339 time; default now |

```bash
quicbaas ts write --metric cpu.usage --value 75.5 --tags host=server1,region=us-east-1
```

## write-batch

Write the points of a JSON file. A point whose `timestamp` is missing or not
RFC 3339 gets the current time. Over MCP the points are written one by one, and
the command succeeds when at least one was written.

```bash
quicbaas ts write-batch points.json
```

```json
[
  {"metric": "cpu.usage", "value": 75.5, "tags": {"host": "server1"}, "timestamp": "2024-01-15T10:00:00Z"},
  {"metric": "cpu.usage", "value": 82.3, "tags": {"host": "server2"}, "timestamp": "2024-01-15T10:00:00Z"}
]
```

## query

Read a time range. `--metric`, `--start` and `--end` are required.

| Flag | Meaning |
|---|---|
| `--metric` | Metric name |
| `--start`, `--end` | RFC 3339 times |
| `--tags` | Only points with these tags |
| `--aggregation` | `avg`, `sum`, `min`, `max` or `count` |
| `--interval` | Aggregation interval in seconds |
| `--group-by` | Tag names to group by |
| `--limit` | Most points to return; default 100 |

```bash
quicbaas ts query --metric cpu.usage \
  --start 2024-01-15T09:00:00Z --end 2024-01-15T10:00:00Z \
  --aggregation avg --interval 300 --group-by host
```

Over MCP, `--group-by` and `--limit` have no effect, and `--aggregation` needs
`--interval`.

## delete

Delete the points of a metric in a time range. `--metric` is required. The
command does not ask for confirmation.

| Flag | Meaning |
|---|---|
| `--metric` | Metric name |
| `--tags` | Only series with these tags |
| `--start`, `--end` | The time range, RFC 3339. Give both: only one is an error and nothing is sent; with neither, the command reports success and deletes nothing |

```bash
quicbaas ts delete --metric cpu.usage --start 2024-01-01T00:00:00Z --end 2024-01-02T00:00:00Z
```

## set-retention

Set the retention policy of a metric. `--duration` is required.

| Flag | Meaning |
|---|---|
| `--duration` | How long to keep data, in seconds |
| `--resolution` | Downsampling interval, in seconds |
| `--aggregation` | Downsampling function; default `avg`. Over MCP it is sent only with `--resolution` |

```bash
quicbaas ts set-retention cpu.usage --duration 2592000 --resolution 300 --aggregation max
```

## get-retention

```bash
quicbaas ts get-retention cpu.usage --output json
```

## list-metrics

| Flag | Meaning |
|---|---|
| `--prefix` | Only metrics whose name starts with this text |
| `--limit` | Most metrics to return; default 100 |
| `--cursor` | No effect: the server returns one page and no cursor |

```bash
quicbaas ts list-metrics --prefix cpu.
```
