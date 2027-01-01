# Observability — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every health and metrics call on every transport, with its permission.

Unix is gRPC over a Unix socket, so its column equals gRPC. QUIC is the
REST route over HTTP/3 on the REST port, served when TLS is configured; see
[multiprotocol-api](../multiprotocol-api/architecture.md#quic-sdk-client-only).

| Capability | REST | gRPC | QUIC | MCP | Unix | Embedded | Permission |
|---|---|---|---|---|---|---|---|
| Overall health | `GET /api/v1/health` | `quicbaas.v1.QuicBaaS/Health` | as REST | `qrdb_health` | as gRPC | `quicbaas.Health/Check` | public |
| Liveness | `GET /api/v1/health/live` | `MISSING` | as REST | `quicbaas_liveness` | as gRPC | `quicbaas.Health/Liveness` | public |
| Readiness | `GET /api/v1/health/ready` | `MISSING` | as REST | `quicbaas_readiness` | as gRPC | `quicbaas.Health/Readiness` | public |
| Ping | `MISSING` | `MISSING` | `MISSING` | `MISSING` | as gRPC | `quicbaas.Health/Ping` | public |
| Metrics | `GET /api/v1/metrics/` | `MISSING` | as REST | `MISSING` | as gRPC | `MISSING` | any signed-in caller |
| Performance summary | `GET /api/v1/metrics/performance` | `MISSING` | as REST | `MISSING` | as gRPC | `MISSING` | any signed-in caller |
| Node health of go-qrdb | `GET /health` | `qrdb.v1.QRDBService/Health` | as REST | `MISSING` | as gRPC | `MISSING` | public |
| Shard of an entity | `GET /api/v1/debug/route/{type}/{id}` | `MISSING` | as REST | `MISSING` | as gRPC | `MISSING` | `admin:status` |

The shard route exists only when the server runs with
`QUICBAAS_ENABLE_DEBUG_ROUTES=1`. It answers the shard number as plain text.

## Health answers

The three REST calls answer the same JSON shape:

```json
{
  "status": "healthy",
  "checks": {"service": {"status": "pass", "message": "service is ready"}},
  "timestamp": "...",
  "uptime": "..."
}
```

| Route | Answer |
|---|---|
| `/api/v1/health` | 200, or 503 when the status is `unhealthy`. The check is named `raft`. |
| `/api/v1/health/live` | 200 while the process answers. The check is named `server`. |
| `/api/v1/health/ready` | 200, or 503 with the reason in the check `service`. |

`GET /health` is not one of these three. The embedded go-qrdb node answers it
with `{"status": "ok", "is_leader": true}`, and with 503 when `status` is not
`ok`. While the server is sealed, the path answers as `/api/v1/health` does.

The gRPC `Health` call answers `status`, `node_id`, `version` and
`uptime_seconds`, and `details` when the request sets `include_details`.
`version` is always `1.0.0`; it is not the version of the build. The
MCP tool `qrdb_health` takes the same choice as `includeDetails`.

## Go client

`Client.ClusterMgmt().Health()` has `Ping`, `Liveness` and `Readiness`.

- **gRPC and Unix**: all three call the one `Health` RPC, so each reports the
  overall health.
- **MCP**: `Liveness` and `Readiness` call the tools above. `Ping` has no tool.
- **REST**: the client asks for `/health/live`, `/health/ready` and
  `/health/ping`. The server does not serve these paths. Call the REST routes
  in the table with an HTTP client instead.

## Health of one subsystem

These are REST routes of other features. Each needs a signed-in caller with
the permission.

| Route | Permission |
|---|---|
| `GET /api/v1/ollama/health` | `ollama:health` |
| `GET /api/v1/orchestrator/health` | `orchestrator:health` |
| `GET /api/v1/vector/health` | `vector:namespace_list` |
| `GET /api/v1/xkms/health` | `admin:health` |
| `GET /api/v1/object-backends/{name}/health` | `objstore:read_backend` |

## Performance summary

`/api/v1/metrics/performance` answers JSON with `throughput`, `latency`,
`storage` and `pool`, and `"status": "beta"`. Its throughput and latency come
from a metric that is not in the served registry, and nothing fills `storage`
and `pool`, so every number is always zero. Use
`/api/v1/metrics/`.
