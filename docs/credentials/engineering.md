# Credentials — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-27

This page is the Go SDK view of named credentials. The service behind it
is go-qrdb's; its internals are in
[go-qrdb's credentials engineering](https://github.com/jeremyhahn/go-qrdb/blob/main/docs/credentials/engineering.md).
How a node serves it is in [Architecture](architecture.md); the wire
surface and permissions are in [API](api.md).

## Accessor

```go
creds, err := client.Security().Credentials()
if err != nil {
    return err
}
```

`Credentials()` returns a `QRDBCredentialClient`, an alias of go-qrdb's
`transport.CredentialClient`. The client is chosen by the transport the
SDK client was built with:

| Transport option | Credential client |
|---|---|
| `WithREST()` | go-qrdb REST routes |
| `WithQUIC()` | the same REST routes over HTTP/3 |
| `WithMCP()` | the `qrdb_credential_*` MCP tools |
| gRPC (default), `WithUnix(socketPath)` | `qrdb.v1.QRDBService` RPCs, with the client's bearer token attached |
| `WithEmbedded(...)` with `WithEmbeddedQRDB(QRDBEmbeddedServicers{Credential: ...})` | the given servicer, in process |

With `WithEmbedded` alone and no qrdb servicers, `Credentials()` returns a
configuration error.

## Methods

| Method | Request → response | Purpose |
|---|---|---|
| `CredentialStore(ctx, name, value)` | `[]byte` | Store a value under the barrier or in memory. |
| `CredentialSubmit` | `{Name, Value}` | Submit a value. Under `manual`, a waiting retrieve receives it and a name that already has a value is refused; under `barrier`, it is a store. |
| `CredentialRetrieve(ctx, name)` | → `[]byte` | Current value. Under `manual`, waits until a value is submitted or the context ends. |
| `CredentialRetrieveVersion` | `{Name, Version}` → `{Value}` | Value of one version; `Version: 0` is the current one. |
| `CredentialRotate` | `{Name, NewValue, GracePeriodSeconds}` → `{Name, PreviousVersion, NewVersion, GraceUntilUnix}` | Replace the current value and keep the previous one readable for the grace period. |
| `CredentialListVersions` | `{Name}` → `{Name, Versions}` | Metadata of the current version and every unexpired grace version. |
| `CredentialGCExpired` | `{Name}` → `{Reaped}` | Remove the versions whose grace period has elapsed. |
| `CredentialList` | `{}` → `{Names}` | Names only. |
| `CredentialDelete(ctx, name)` | | Remove the credential. Under `barrier`, a version still in its grace period stays readable by number until the grace period ends. |
| `CredentialStrategy(ctx)` | → `{Strategy}` | `manual` or `barrier`. |

Values are `[]byte`. Each entry of `Versions` has `Version`, `IsCurrent`,
`CreatedAtUnix` and `GraceUntilUnix`; it never carries a value.
`CreatedAtUnix` is not set for the current version; for an earlier one it is
the time of the rotation that replaced it.

## Rotation and grace

- A rotate of a name that does not exist yet stores version 1.
- `GracePeriodSeconds: 0` wipes the previous version at once. A negative
  grace is refused.
- A version whose grace period has elapsed is denied on read even before
  `CredentialGCExpired` removes it.
- Nothing reaps expired versions on its own. Call `CredentialGCExpired`
  per name, for example from a periodic job over `CredentialList`.

```mermaid
sequenceDiagram
    participant App as Application
    participant Node as quicbaasd
    App->>Node: CredentialRotate(db-password, v2, grace=24h)
    Node-->>App: PreviousVersion=1, NewVersion=2, GraceUntilUnix
    App->>Node: CredentialRetrieveVersion(db-password, 1)
    alt within grace
        Node-->>App: v1 value
    else after grace
        Node-->>App: not found
    end
    App->>Node: CredentialGCExpired(db-password)
    Node-->>App: Reaped=1
```

## Generated credentials

A credential that dynamic secrets generated, named `dynamic-<id>`, is
readable through these methods only while its lease is active, and none of
them changes it. See
[Architecture](architecture.md#lease-guard-on-generated-credentials) and
[Dynamic Secrets](../secrets/dynamic-secrets.md).

## Errors

| Condition | What the SDK returns |
|---|---|
| Unknown name or version | not found (REST 404, gRPC `NOT_FOUND`) |
| Version whose grace period has elapsed | not found, the same as an unknown version |
| Empty name or value, or a negative grace | invalid argument (REST 400, gRPC `INVALID_ARGUMENT`) |
| `CredentialSubmit` of a name that has a value, under `manual` | already exists (REST 409, gRPC `ALREADY_EXISTS`) |
| Strategy that cannot enumerate | unimplemented (REST 501, gRPC `UNIMPLEMENTED`) |
| Node sealed | unavailable (REST 503, gRPC `UNAVAILABLE`) |
| No credential service on the node | unimplemented (REST 501, gRPC `UNIMPLEMENTED`) |
| Missing `credentials:*` permission | permission denied (REST 403, gRPC `PERMISSION_DENIED`) |

`sdk/go` re-exports no credential error of its own. go-qrdb's
`ErrVersionExpired` and `ErrEnumerationNotSupported` are in go-qrdb's SDK
package, `github.com/jeremyhahn/go-qrdb/sdk/go`.

## Example: rolling rotation

```go
package main

import (
    "context"
    "crypto/rand"
    "fmt"
    "log"
    "time"

    quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
    qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

func main() {
    client, err := quicbaas.NewClient("kms.example.com:8443",
        quicbaas.WithTLS(quicbaas.TLSConfig{
            CertFile: "client.crt",
            KeyFile:  "client.key",
            CAFile:   "ca.crt",
        }),
    )
    if err != nil {
        log.Fatal(err)
    }
    defer client.Close()

    creds, err := client.Security().Credentials()
    if err != nil {
        log.Fatal(err)
    }
    ctx := context.Background()

    next := make([]byte, 32)
    if _, err := rand.Read(next); err != nil {
        log.Fatal(err)
    }

    resp, err := creds.CredentialRotate(ctx, &qrdbtransport.CredentialRotateRequest{
        Name:               "db-password",
        NewValue:           next,
        GracePeriodSeconds: int64((24 * time.Hour) / time.Second),
    })
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("v%d -> v%d, grace until %d\n",
        resp.PreviousVersion, resp.NewVersion, resp.GraceUntilUnix)

    // After every reader has moved to the new value.
    gc, err := creds.CredentialGCExpired(ctx, &qrdbtransport.CredentialGCRequest{
        Name: "db-password",
    })
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("reaped %d\n", gc.Reaped)
}
```

## See also

- [CLI](cli.md): the `quicbaas credential` verbs over the same methods.
- [Go SDK](../go-sdk/user.md)
