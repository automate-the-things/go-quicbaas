# Composition — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23

You can use QuicBaaS as a server that clients connect to, or run it inside your
own Go program. This page covers the second way.

## When to run it inside your program

Embed the server when one program needs the database, users, secrets and keys,
and no other machine connects to it. Run `quicbaasd` when several programs or
hosts share the data.

An embedded server is not a security boundary. Your program shares its memory
with it and can call it without a login.

## Start a server in your program

```go
srv, err := quicbaas.NewServer(cfg)
if err != nil {
    return err
}
defer srv.Shutdown(context.Background())

if err := srv.Start(); err != nil {
    return err
}
```

Start `cfg` from `quicbaas.EmbeddedServerConfig()`. It sets `server.embedded`, so
`Start` returns when the server is ready, and it opens no network listener.
Without `server.embedded`, `Start` blocks until the server is told to stop.

Put the `Shutdown` call directly after `NewServer`. A failed `Start` does not
clean up after itself. `Shutdown` is safe to call more than once and on a server
that never started. A process can run one server at a time.

## Unseal at start

A server whose seal uses a passphrase needs the passphrase when it is created:

```go
srv, err := quicbaas.NewServer(cfg, server.WithSealPassphrase(passphrase))
```

`server` is `github.com/jeremyhahn/go-quicbaas/pkg/server`. Without the
passphrase, an embedded server refuses to start and the error says so. You can
also use a hardware seal, which needs no passphrase. See
[Barrier](../barrier/user.md).

## Connect a client to it

Do this after `srv.Start()` has returned. Before that the database services do
not exist yet:

```go
servicers := quicbaas.QRDBEmbeddedServicers{
    KV:      srv.GetQRDBKVServicer(),
    Admin:   srv.GetQRDBAdminServicer(),
    Barrier: srv.GetDataPlaneBarrierService(),
    Tenant:  srv.GetQRDBTenantServicer(),
}

client, err := quicbaas.NewClient("embedded",
    quicbaas.WithEmbedded(srv.Service()),
    quicbaas.WithEmbeddedQRDB(servicers),
)
```

The address must not be empty; the embedded client does not use it.

- `WithEmbedded` covers the QuicBaaS services.
- `WithEmbeddedQRDB` covers the barrier, ceremonies, credentials, tenants, vector
  search and the other database services. Its `KV` and `Admin` fields are
  required. A call to a service you left out returns an error that names it.
- `Barrier` must be the server's own barrier, which is kept on disk when the
  server has a data directory. Take it from `GetDataPlaneBarrierService`; do not
  build another one. See [Barrier](../barrier/architecture.md#boot).

Without `WithEmbeddedQRDB`, the first call to a database service fails with a
configuration error.

## Add your own service

A program that embeds the server can publish its own REST, gRPC and MCP calls on
the same ports, with the same login and permissions. See
[Host module seam](architecture.md#host-module-seam).

## Try commands without a server

`--transport embedded` makes the CLI start its own server:

```bash
quicbaas --transport embedded data put user john '{"name":"John"}'
```

By default the data is in a temporary directory that is deleted when the command
ends. It ignores your server config and needs no login.

To keep the data for the next command, name a directory with `--data-dir`, or
with the environment variable `QUICBAAS_EMBEDDED_DATA_DIR`; the flag wins:

```bash
export QUICBAAS_EMBEDDED_DATA_DIR="$HOME/quicbaas-try"
quicbaas --transport embedded data put user john '{"name":"John"}'
quicbaas --transport embedded data get user john
```

The directory is created if it is missing, and its permissions are set to
`0700`. The command refuses a directory that holds other data, such as a
server's store, and one that another command is using.

These services are not wired in this mode and return an error: the ceremony
certificate authority, custodian groups, shares, authentication factor plugins,
roles and backups.

## Choose where keys are kept

Set the `crypto:` block in the server config. See
[engineering.md](engineering.md#crypto-backend-selection-crypto).

## Choosing the composition of a server

No command changes the composition of a running server. It is built once, at
start, from the `crypto:`, `kms:` and `seal:` configuration blocks and from the
`quicbaasd` flags `--fips` and `--data-dir`. To change a backend, change the
configuration and restart. [Composition — CLI](cli.md) says what each of them
decides.
