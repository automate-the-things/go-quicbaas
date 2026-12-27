# Examples quickstart

How to build the example programs in this directory, start a server for them,
and what each one prints. [README.md](README.md) lists the same examples.

## What you need

- Go 1.27.5, the version in [`go.mod`](../go.mod).
- The module's dependencies, which Go downloads on the first build.
- A running `quicbaasd` for every example except `client/lease`.

Run every command on this page from the root of the repository.

## Build the examples

```bash
mkdir -p bin/examples
go build -o bin/examples/ ./examples/...
```

This writes twelve programs: `abac`, `auth`, `backup`, `embedding`, `iam`,
`kms`, `lease`, `mcp`, `registry`, `secrets`, `timeseries` and `vector`. You can
also run one without building it first, with `go run ./examples/client/kms`.

## Start a server

```bash
make build
QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN=quicbaas.example.test \
  ./bin/quicbaasd start --data-dir ./data
```

The first start issues the admin certificate and needs a trust domain for it;
without one the server exits with `iam.spiffe_trust_domain is required to issue
the admin certificate`. See the
[bootstrap CLI page](../docs/bootstrap/cli.md) for the setting.

With no other option the server listens on `127.0.0.1`:

| Port | Protocol |
|------|----------|
| 9443 | gRPC |
| 8443 | REST, over HTTPS and over HTTP/3 |
| 11443 | MCP, over HTTPS |

It writes its CA certificates to `./data/certs/ca-chain.crt` and the admin
certificate and key to `./data/admin/admin.crt` and `./data/admin/admin.key`.

Vector search, time series and backup are off until they are configured. To
turn them on for the examples that call them, add these variables to the start
command:

```bash
QUICBAAS_VECTOR_ENABLED=true
QUICBAAS_TIMESERIES_ENABLED=true
QUICBAAS_BACKUP_ENABLED=true
```

## Run an example

The eleven examples that use the Go SDK take the same two flags:

| Flag | Default | Meaning |
|------|---------|---------|
| `-transport` | `grpc` | `grpc`, `rest` or `quic` |
| `-address` | `localhost:50051` | The server's address |

`client/registry` also takes `-service`, the service name to register, which
defaults to `payments`. `client/mcp` has its own flags; see
[MCP](#mcp).

The default address is not a port the server listens on by default, so always
pass `-address`. Every listener serves TLS with a certificate from the server's
own CA, and the examples have no flag for a CA file. On Linux, point Go at the
file with `SSL_CERT_FILE`:

```bash
export SSL_CERT_FILE="$PWD/data/certs/ca-chain.crt"

# REST over HTTPS
./bin/examples/kms -transport rest -address https://localhost:8443

# REST over HTTP/3, on the same port number
./bin/examples/kms -transport quic -address localhost:8443
```

Each example prints its name, the transport and the address, then its numbered
steps:

```text
=== QuicBaaS KMS Example ===
Transport: rest
Address:   https://localhost:8443

Step 1: Generating AES-256-GCM encryption key...
```

### How far each example gets

The examples have no flag for a token or a client certificate, and the server
answers no request for data without one. Against the server started above:

| Transport | Result |
|-----------|--------|
| `grpc` | The example stops before its first step: `Failed to create client: CONFIGURATION: grpc.buildDialOptions: TLS configuration is required for all connections`. |
| `rest`, `quic` | The example connects. The first call that needs a token fails with `UNAUTHORIZED ... platform bearer authorization is missing`, and the example exits with status 1. |

Two examples run to the end over `rest` and `quic`: `client/lease`, which
prints sample data and calls no server, and `client/auth`, which prints sample
data in place of each call that fails.

To use an example's calls in a program of your own, give
`quicbaas.NewClient` a TLS configuration and a token, with `WithTLSConfig` and
`WithAuthToken`. The [Go SDK pages](../docs/go-sdk/user.md) cover the client.

## The examples

The steps below are what each program does once its calls are accepted.

| Example | Steps | Needs on the server |
|---------|-------|---------------------|
| [`client/kms`](client/kms/main.go) | Creates an AES-256-GCM key and a signing key, lists and reads them, encrypts, decrypts, signs, verifies, rotates and deletes | |
| [`client/secrets`](client/secrets/main.go) | Stores database, API and certificate secrets, updates one, reads the latest version and version 1, lists by prefix, deletes | |
| [`client/iam`](client/iam/main.go) | Creates a tenant, three roles and three users, assigns a role, suspends and restores a user, updates the tenant, deletes all of it | |
| [`client/abac`](client/abac/main.go) | Creates the tenant `demo-tenant` if it is absent, then creates, validates, tests and simulates policies, including one by time and one by IP address | |
| [`client/registry`](client/registry/main.go) | Resolves and watches a service, registers an endpoint under a ten second lease, renews it, removes it | |
| [`client/backup`](client/backup/main.go) | Writes data, takes two backups, lists and verifies them, restores after a simulated loss; the schedule and retention steps only print settings | Backup |
| [`client/embedding`](client/embedding/main.go) | Stores documents with 128-dimension embeddings, then searches them; the program makes up the embeddings and calls no model | Vector search |
| [`vector`](vector/main.go) | Stores document vectors, then runs similarity and hybrid searches, and deletes | Vector search |
| [`timeseries`](timeseries/main.go) | Writes CPU, memory and latency points, then queries them raw, aggregated and downsampled | Time series |
| [`client/auth`](client/auth/main.go) | Goes through login, token, session and other authentication calls in six parts; prints `[Demo]` data where a call fails | |
| [`client/lease`](client/lease/main.go) | Prints a lease's life in seven steps from sample data in the program | No server |
| [`client/mcp`](client/mcp/main.go) | Talks JSON-RPC to the MCP endpoint; see below | |

Both backups that `client/backup` takes are made with the same request; the
second one is labelled incremental in the output only.

## MCP

`client/mcp` uses HTTPS directly and not the SDK. It takes these flags:

| Flag | Default | Meaning |
|------|---------|---------|
| `-address` | `http://localhost:8888` | The server's address; the program adds `/mcp` |
| `-token` | empty | The bearer token to send |
| `-verbose` | `false` | Print more detail |

The server's MCP port wants HTTPS and a token for every request, `initialize`
included. Log in with the admin certificate and print the token:

```bash
./bin/quicbaas --data-dir ./data \
  --transport grpc --address localhost:9443 --tls \
  --tls-ca ./data/certs/ca-chain.crt \
  --tls-cert ./data/admin/admin.crt --tls-key ./data/admin/admin.key \
  auth login --method mtls --client-cert ./data/admin/admin.crt --show-token
```

Then pass the value printed after `Token:`:

```bash
./bin/examples/mcp -address https://localhost:11443 -token "$TOKEN"
```

Step 1 succeeds and prints the server's name, version and capabilities. The
server then expects the session ID from that reply on every later request. The
example does not send it, so the server answers `Invalid session ID`: step 2
prints a warning, and step 3, which lists the tools, ends the program with
status 1.

## Other examples

- [`cluster-multicast-psk.yaml`](cluster-multicast-psk.yaml) is a configuration
  fragment for finding cluster peers by multicast with a pre-shared key.
- [`orchestration/`](orchestration/README.md) holds two agent workflows, each
  with a script that starts its own server.
