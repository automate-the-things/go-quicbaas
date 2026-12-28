# Time Series — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions.

## Transport matrix

The SDK column names the methods of `quicbaas.TimeSeries`
(`sdk/go/client/timeseries`). `MISSING` means that the transport has no such
operation. All REST paths start with `/api/v1/timeseries`.

| Capability | SDK method | REST | gRPC and Unix socket | MCP tool | Embedded key |
|---|---|---|---|---|---|
| Write a point | `Write` | `POST /write` | `TSWritePoint` | `qrdb_ts_write_point` | `quicbaas.TimeSeries/Write`, `/WritePoint` |
| Write a batch | MISSING | `POST /write-batch` | `TSWriteBatch` | `qrdb_ts_write_batch` | `quicbaas.TimeSeries/WriteBatch` |
| Query a range | `Query` | `POST /query` | `TSQuery` | `qrdb_ts_query` | `quicbaas.TimeSeries/Query`, `/Aggregate` |
| Set the retention policy | `SetRetention` | `PUT /retention/{metric}` | `TSSetRetentionPolicy` | `qrdb_ts_set_retention_policy` | `quicbaas.TimeSeries/SetRetention`, `/SetRetentionPolicy` |
| Read the retention policy | `GetRetention` | `GET /retention/{metric}` | `TSGetRetentionPolicy` | `qrdb_ts_get_retention_policy` | `quicbaas.TimeSeries/GetRetention`, `/GetRetentionPolicy` |
| Delete a series | MISSING | `DELETE /series` | `TSDeleteSeries` | `qrdb_ts_delete_series` | `quicbaas.TimeSeries/DeleteSeries` |
| List metrics | MISSING | `GET /metrics` | `TSListMetrics` | `qrdb_ts_list_metrics` | `quicbaas.TimeSeries/ListMetrics` |

- The Unix socket carries gRPC.
- QUIC is the REST row over HTTP/3, on the REST port; see
  [the multiprotocol page](../multiprotocol-api/architecture.md).
- `GET /metrics` returns at most 100 metrics and has no parameter to change
  that. No transport returns a cursor for a next page, and the `tags` and
  `cursor` of a list request have no effect.
- A write without a timestamp is refused on REST and by the SDK's `Write`. MCP
  uses the server's current time. gRPC takes the missing value as
  1970-01-01T00:00:00Z.
- An empty batch is refused on REST, gRPC and MCP.
- A delete removes points only when the request has both a start and an end
  time.

## Permissions

Each call needs the permission of the go-qrdb call it ends in, and it is the same
on every transport. All start with `timeseries:`.

| Capability | Permission |
|---|---|
| Write a point | `write_point` |
| Write a batch | `write_batch` |
| Query a range | `rich_query` |
| Set the retention policy | `set_retention` |
| Read the retention policy | `get_retention` |
| Delete a series | `delete_series` |
| List metrics | `list_metrics` |

The entity verbs `Aggregate` and `TimeSeriesQuery` read stored entities by a key
scan and need `kv:range`. The built-in Operator holds `timeseries:write_batch` and
`kv:range`; the built-in Admin and Owner hold the others. A call that go-qrdb
refuses answers `403` over REST and `PermissionDenied` over gRPC.

## Retention values

`SetRetention` and `GetRetention` carry a typed `RetentionPolicy` (`Duration`,
`Resolution`, `Aggregation`). On REST, gRPC and MCP, durations travel as whole
seconds and the aggregation as its lower-case name. `GetRetention` returns a
nil `Policy` for a metric without a policy. A zero policy (infinite duration,
no downsampling) also reads as nil.

## The go-qrdb client

`Search().QRDBTimeSeries()` returns `QRDBTimeSeriesClient`, an alias of
go-qrdb's `transport.TimeSeriesClient` (`sdk/go/qrdb.go`). It speaks to the
go-qrdb API, not to the routes above, and has `TSWrite`, `TSWriteBatch`,
`TSWritePoint`, `TSQuery`, `TSRichQuery`, `TSAggregate`, `TSDeleteSeries`,
`TSGetRetention`, `TSSetRetention` and `TSListMetrics`. It uses the transport
and credential of the QuicBaaS client; a client made with `WithEmbeddedQRDB`
calls go-qrdb in the same process. A transport without a time-series adapter
is an invalid-input error, which the first call returns.
