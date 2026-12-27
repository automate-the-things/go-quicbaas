# Observability — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design and boundaries of health, metrics, logging and tracing.

## The problem

Three readers need three different things from a running server:

- a **supervisor or load balancer** needs a fast yes or no without a login;
- an **operator** needs metrics and logs that explain behaviour over time;
- a **developer** needs detail about one request or command.

## Health

| Route | Question it answers |
|---|---|
| `GET /api/v1/health` | Does the node report itself healthy? |
| `GET /api/v1/health/live` | Does the process answer? |
| `GET /api/v1/health/ready` | Can the node take traffic? |

Liveness and readiness are separate because a node that waits for its cluster
is alive and not ready. One shared answer would make a supervisor restart it.

What readiness looks at:

- a standalone node is always ready;
- a cluster node is ready when every shard has a leader;
- the seal state is not part of the answer. Ask the
  [barrier](../barrier/user.md) for it.

The three probes are public on REST, on gRPC as one `Health` call and on MCP as
three tools. On REST and gRPC they also answer while the server is sealed. A
server that starts sealed listens on `server.sealed_bind_host` until it is
unsealed. The default is `127.0.0.1`, so a probe from another host gets no
answer until then.

Some subsystems have their own health route, so a failed embedding provider does not make the whole
node look unready. Those routes need a permission; [api.md](api.md) lists them.

## Metrics

The REST server serves one Prometheus registry on `GET /api/v1/metrics/`. The
caller must be signed in. [engineering.md](engineering.md) lists the metric
families.

A second registry, in `pkg/metrics`, holds the metrics of object storage, the
parameter store, orchestration and others. No route serves it, so a scraper
does not see them.

## Logging

`quicbaasd` and `quicbaas` write structured logs. The logger comes from
go-qrdb; `pkg/logger` re-exports it. The server writes to standard output or to
the file given with `--log-file`. The command line tool writes to standard
error, so its logs do not mix with command output.

## Tracing

Only the `quicbaas` command line tool can set up a trace exporter, and only when
it is built with the `otel` build tag. The project's build targets and images do
not set the tag; without it the tracing settings do nothing. Spans are created
by the REST and gRPC server code, not by the client code, so a command that
calls a server exports none. The server exports no traces. The library `pkg/tracing` exists, and no part of the server uses it.

## Alternatives rejected

- **One health endpoint.** It would cause the restart loop described above.
- **A login for the health probes.** A probe with a token fails in the states
  it exists to report.
- **OpenTelemetry in every build.** The build tag keeps the dependency out of
  builds that never export a trace.

## Trust boundaries

- **Health is public.** It tells anyone who can reach the port whether the node
  is up and ready. The probes share the listener of the REST API and cannot be
  bound apart from it; limit access with the network or a proxy.
- **Metrics need a login.** They describe the whole node. Let only the scraper
  reach the route.
- **Logs are not redacted.** The logger writes each field as it gets it.
- **Trace export is not encrypted.** The `otlpgrpc` exporter connects without
  TLS. Send it only to a collector on a trusted network.

## What this feature does not do

- It does not alert. It has no thresholds and no notification path.
- It does not store history. A scraper does.
- It is not the audit trail. See [audit logging](../audit-logging/).
