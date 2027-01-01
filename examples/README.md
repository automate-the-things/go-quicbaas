# QuicBaaS Examples

> **Status: NORMATIVE** · Last verified: 2026-12-27

Runnable programs that call a QuicBaaS server through the Go SDK, plus a
cluster config file and two orchestration workflows.

## What you need

- Go 1.27.5, the version in [go.mod](../go.mod).
- A running server that is initialized and unsealed (see
  [docs/bootstrap/](../docs/bootstrap/) and [docs/barrier/](../docs/barrier/)):

  ```bash
  make build
  ./bin/quicbaasd start --grpc-port 9443 --http-port 8443 --data-dir ./data
  ```

- The certificate of the CA that issued the server's certificate, and an access
  token. [QUICKSTART.md](QUICKSTART.md) is a guided first run.

## SDK examples

Run them from the repository root, with these flags:

| Flag | Default | Meaning |
|------|---------|---------|
| `-transport` | `grpc` | `grpc`, `rest` or `quic`; the server does not serve QUIC |
| `-address` | `localhost:9443` | Server address; for `rest` use `https://host:port` |
| `-ca-cert` | system trust store | PEM file of the CA that issued the server's certificate |
| `-token` | none | Access token |

```bash
go run ./examples/client/kms -ca-cert ca.pem -token "$TOKEN"
go run ./examples/client/kms -transport rest -address https://localhost:8443 -ca-cert ca.pem -token "$TOKEN"
```

| Example | What it shows | Command |
|---------|---------------|---------|
| [client/abac](client/abac/main.go) | ABAC policies, their matchers and conditions | `go run ./examples/client/abac` |
| [client/auth](client/auth/main.go) | Identity providers, a token's claims and sessions, OpenID discovery | `go run ./examples/client/auth` |
| [client/backup](client/backup/main.go) | Create, list, verify and restore backups | `go run ./examples/client/backup` |
| [client/embedding](client/embedding/main.go) | A RAG workflow with simulated embeddings | `go run ./examples/client/embedding` |
| [client/iam](client/iam/main.go) | Tenants, users, roles and permissions | `go run ./examples/client/iam` |
| [client/kms](client/kms/main.go) | Create, list, rotate and use keys | `go run ./examples/client/kms` |
| [client/lease](client/lease/main.go) | The lease of a generated credential: renew, list, revoke | `go run ./examples/client/lease` |
| [client/registry](client/registry/main.go) | Register a service instance under a lease, resolve it, watch it | `go run ./examples/client/registry` |
| [client/secrets](client/secrets/main.go) | Versioned secrets: store, read, list, delete | `go run ./examples/client/secrets` |
| [timeseries](timeseries/main.go) | Write, query and aggregate time series | `go run ./examples/timeseries` |
| [vector](vector/main.go) | Vector and hybrid search | `go run ./examples/vector` |
| [client/mcp](client/mcp/main.go) | Call the MCP server as an AI agent would; it has its own flags, below | `go run ./examples/client/mcp` |

Three examples have one more flag: `client/auth` has `-tenant` (`default`),
`client/lease` has `-role` (`example-lease`), `client/registry` has `-service`
(`payments`).

`client/auth` cannot finish yet: the SDK's gRPC and REST transports do not carry
the OpenID discovery calls, so it ends there, or earlier over REST, with an error.

`client/mcp` takes `-address` (default `http://localhost:8888`; the server's
default MCP port is 11443), `-token` (default none) and `-verbose`.

## Config file and workflows

- [cluster-multicast-psk.yaml](cluster-multicast-psk.yaml), passed to `quicbaasd` with `--config`: nodes find each other by multicast (group `239.255.77.77`, port `63777`) and authenticate discovery with a pre-shared key. The file enables the seal, which secrets require. A node without a TPM starts sealed: unseal it with `quicbaas barrier init` the first time and `quicbaas barrier unseal` after each restart (see [docs/barrier/](../docs/barrier/)).
- [orchestration/README.md](orchestration/README.md): two workflows that the orchestration engine runs with coding agents on a local Ollama. Each folder has a `workflow-template.yaml` and a `run.sh`, which writes the generated project to an `output/` folder beside it:
  - [orchestration/tictactoe](orchestration/tictactoe/README.md): a tic-tac-toe game in JavaScript with a web front end
  - [orchestration/calculator](orchestration/calculator/README.md): a calculator web app in JavaScript

More: [Go SDK documentation](../docs/go-sdk/), [documentation index](../docs/README.md).
