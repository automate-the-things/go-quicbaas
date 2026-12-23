# Time Series — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions.

## Transport matrix

The SDK column names the methods of `quicbaas.TimeSeries`
(`sdk/go/client/timeseries`). `MISSING` means that the transport has no such
operation. All REST paths start with `/api/v1/timeseries`.

| Capability | SDK method | REST | gRPC and Unix socket | MCP tool | Embedded key | Permission |
|---|---|---|---|---|---|---|
| Write a point | `Write` | `POST /write` | `TSWritePoint` | `qrdb_ts_write_point` | `quicbaas.TimeSeries/Write`, `/WritePoint` | `timeseries:write` |
| Write a batch | MISSING | `POST /write-batch` | `TSWriteBatch` | `qrdb_ts_write_batch` | `quicbaas.TimeSeries/WriteBatch` | `timeseries:write` |
| Query a range | `Query` | `POST /query` | `TSQuery` | `qrdb_ts_query` | `quicbaas.TimeSeries/Query`, `/Aggregate` | `timeseries:write` |
| Set the retention policy | `SetRetention` | `PUT /retention/{metric}` | `TSSetRetentionPolicy` | `qrdb_ts_set_retention_policy` | `quicbaas.TimeSeries/SetRetention`, `/SetRetentionPolicy` | `timeseries:write` |
| Read the retention policy | `GetRetention` | `GET /retention/{metric}` | `TSGetRetentionPolicy` | `qrdb_ts_get_retention_policy` | `quicbaas.TimeSeries/GetRetention`, `/GetRetentionPolicy` | `timeseries:query` |
| Delete a series | MISSING | `DELETE /series` | `TSDeleteSeries` | `qrdb_ts_delete_series` | `quicbaas.TimeSeries/DeleteSeries` | `timeseries:delete_series` |
| List metrics | MISSING | `GET /metrics` | `TSListMetrics` | `qrdb_ts_list_metrics` | `quicbaas.TimeSeries/ListMetrics` | `timeseries:query` |

- The Unix socket carries gRPC.
- QUIC is the REST row over HTTP/3 in the SDK. The server does not serve
  HTTP/3; see [the multiprotocol page](../multiprotocol-api/architecture.md).
- The permission column is the REST permission. `POST /query` needs
  `timeseries:write` although it only reads.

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
and credential of the QuicBaaS client. A selection without an authenticated
adapter is an error; the client never dials unauthenticated.
