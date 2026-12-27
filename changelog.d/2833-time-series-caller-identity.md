### Changed

- Time-series batch writes, metric listings and retention policy reads and writes run as the caller who made them, so they now need the caller's own go-qrdb time-series permission. The retention of fleet device telemetry stays the platform's own work (#2833).
- **Breaking:** the REST, gRPC and MCP gate of each time-series verb asks the
  permission of the go-qrdb call the verb ends in. A custom role that names an
  old permission needs the new one (#2833):

  | Verb | Before | Now |
  |---|---|---|
  | Write a point | `timeseries:write` (REST, MCP), `timeseries:write_point` (gRPC) | `timeseries:write_point` |
  | Write a batch | `timeseries:write` (REST, MCP), `timeseries:write_batch` (gRPC) | `timeseries:write_batch` |
  | Rich query (`POST /api/v1/timeseries/query`, `TSQuery`) | `timeseries:write` (REST), `timeseries:query` (gRPC, MCP) | `timeseries:rich_query` |
  | List metrics | `timeseries:query` (REST), `timeseries:list_metrics` (gRPC) | `timeseries:list_metrics` |
  | Read a retention policy | `timeseries:query` (REST), `timeseries:get_retention` (gRPC) | `timeseries:get_retention` |
  | Set a retention policy | `timeseries:write` (REST), `timeseries:set_retention` (gRPC) | `timeseries:set_retention` |
  | Delete a series | `timeseries:delete_series` | `timeseries:delete_series` |
  | `Aggregate`, `quicbaas_aggregate` | `timeseries:aggregate` | `kv:range` |
  | `TimeSeriesQuery` | `timeseries:query` | `kv:range` |

  `Aggregate` and `TimeSeriesQuery` read stored entities by a key scan, which
  go-qrdb guards with `kv:range`. The built-in Operator holds
  `timeseries:write`, `write_batch`, `query` and `aggregate`, and `kv:range`: it
  writes batches and runs `Aggregate` and `TimeSeriesQuery`. go-qrdb refuses it
  a rich query, a single point, a metrics list, a series delete and the
  retention policy, and the gate now says so. The built-in Admin and Owner hold
  those permissions.

### Fixed

- A time-series call go-qrdb refuses answers 403 over REST and
  `PermissionDenied` over gRPC instead of a server error (#2833).
- The platform's service principal holds the four go-qrdb permissions its own named tasks need (#2833).
