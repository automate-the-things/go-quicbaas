# QuicBaaS Examples

> **Status: NORMATIVE** · Last verified: 2026-12-23

Runnable programs that call a QuicBaaS server through the Go SDK, plus a
cluster config file and two orchestration workflows.

## Before you run them

Every program here is a client. It needs a running server that is
initialized and unsealed (see [docs/bootstrap/](../docs/bootstrap/) and
[docs/barrier/](../docs/barrier/)). For example:

```bash
make build
./bin/quicbaasd start --grpc-port 9443 --http-port 8443 --data-dir ./data
```

The examples' built-in addresses do not match the server's ports, so always
pass `-address`.

## SDK examples

Run each from the repository root:

```bash
go run ./examples/client/kms -address localhost:9443
go run ./examples/client/kms -transport rest -address http://localhost:8443
```

| Example | What it calls |
|---------|---------------|
| [client/abac](client/abac/main.go) | ABAC policies and permission checks |
| [client/auth](client/auth/main.go) | Authentication |
| [client/backup](client/backup/main.go) | Backup and restore |
| [client/embedding](client/embedding/main.go) | Embedding generation |
| [client/iam](client/iam/main.go) | IAM |
| [client/kms](client/kms/main.go) | Key management and crypto |
| [client/lease](client/lease/main.go) | Leases |
| [client/registry](client/registry/main.go) | Service registry: register an instance under a lease, resolve it, watch it |
| [client/secrets](client/secrets/main.go) | Secrets |
| [timeseries](timeseries/main.go) | Time series |
| [vector](vector/main.go) | Vector search |

Flags shared by these examples:

| Flag | Default | Meaning |
|------|---------|---------|
| `-transport` | `grpc` | `grpc`, `rest` or `quic` |
| `-address` | `localhost:50051` | Server address; for `rest` use `http://host:port` |
| `-service` | `payments` | Service name to register under (`client/registry` only) |

The server does not serve QUIC, so `-transport quic` has nothing to connect
to. See [docs/README.md](../docs/README.md).

## MCP example

[client/mcp](client/mcp/main.go) calls the MCP server as an AI agent would.

```bash
go run ./examples/client/mcp -address http://localhost:11443 -token "$TOKEN"
```

| Flag | Default | Meaning |
|------|---------|---------|
| `-address` | `http://localhost:8888` | MCP server address; the server's default MCP port is 11443 |
| `-token` | none | Access token |
| `-verbose` | `false` | Verbose output |

## Cluster config

[cluster-multicast-psk.yaml](cluster-multicast-psk.yaml) is a config file for
a cluster whose nodes find each other by multicast (group `239.255.77.77`,
port `63777`) and authenticate discovery with a pre-shared key. Pass it to
`quicbaasd` with `--config`.

The file enables the seal, which secrets require. A node without a TPM starts
sealed: unseal it with `quicbaas barrier init` the first time and
`quicbaas barrier unseal` after each restart (see
[docs/barrier/](../docs/barrier/)).

## Orchestration workflows

[orchestration/](orchestration/README.md) holds two workflows that the
orchestration engine runs with coding agents on a local Ollama. Each folder has
a `workflow-template.yaml`, a `run.sh` and the `output/` of one run:

- [orchestration/tictactoe](orchestration/tictactoe/README.md): a tic-tac-toe game in Go with a web front end
- [orchestration/calculator](orchestration/calculator/README.md): a calculator web app in JavaScript

## More

- [QUICKSTART.md](QUICKSTART.md)
- [Go SDK documentation](../docs/go-sdk/)
- [Documentation index](../docs/README.md)
