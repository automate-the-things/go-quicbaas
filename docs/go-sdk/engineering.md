# Go SDK — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: exported surface, invariants, errors, configuration. Feature folder: `docs/go-sdk/`.

This page covers how the Go SDK client is configured and how it authenticates.
Every option, with its default, is listed in [api.md](api.md).

## Creating a Client

```go
import "github.com/jeremyhahn/go-quicbaas/sdk/go"

client, err := quicbaas.NewClient(address, opts...)
if err != nil {
    log.Fatal(err)
}
defer client.Close()
```

## Address Formats

| Format | Example | Description |
|--------|---------|-------------|
| TCP | `localhost:50051` | gRPC over TCP |
| Unix socket | `/var/run/quicbaas.sock` | A path starting with `/` is dialled as a Unix socket |
| Unix explicit | `unix:///var/run/quicbaas.sock` | Explicit Unix socket prefix |
| Unix abstract | `unix-abstract://quicbaas` | Linux abstract namespace socket |
| HTTP | `http://localhost:8080` | REST transport |
| HTTPS | `https://localhost:8443` | REST transport with TLS |

An `http://` or `https://` address switches a gRPC client to REST.

## Transport Options

| Transport | Option | Description |
|-----------|--------|-------------|
| gRPC | (default) | Binary protocol over TCP |
| REST | `WithREST()` | HTTP REST API |
| QUIC | `WithQUIC()` | The REST API over HTTP/3 |
| MCP | `WithMCP()` | Model Context Protocol (JSON-RPC 2.0 over HTTP) |
| Embedded | `WithEmbedded(svc)` | In-process calls, no network |
| Unix socket | address or `WithUnix(path)` | gRPC over a Unix domain socket |

```go
client, err := quicbaas.NewClient("http://localhost:8080", quicbaas.WithREST())
client, err := quicbaas.NewClient("localhost:50051", quicbaas.WithQUIC())
client, err := quicbaas.NewClient("http://localhost:8080", quicbaas.WithMCP())
client, err := quicbaas.NewClient("embedded", quicbaas.WithEmbedded(svc))
```

## MCP Transport Configuration

MCP maps QuicBaaS operations to MCP tool calls over JSON-RPC 2.0. It is meant
for AI agent and LLM tool integration.

```go
client, err := quicbaas.NewClient("https://quicbaas.example.com:8443",
    quicbaas.WithMCP(),
    quicbaas.WithMCPAuthToken(token),
)
```

| Option | Description |
|--------|-------------|
| `WithMCP()` | Select the MCP transport |
| `WithMCPAuthToken(token)` | Send a bearer token obtained elsewhere (WebAuthn, smartcard, client credentials) |
| `WithMCPCredentials(user, pass)` | Not supported: MCP serves no password login, so a request that needs authentication is refused before anything is sent. Use `WithMCPAuthToken` |

The server's public tools are `qrdb_health`, `quicbaas_liveness` and `quicbaas_readiness`.

Limits:

- `RequestStream` returns `CodeUnimplemented` on MCP, except for the registry
  watch, which is served as a long poll.
- A request that carries a credential over plaintext `http` is refused unless
  `WithInsecurePlaintextCredentials()` is set.

## Embedded Transport Configuration

The embedded transport calls a `service.QuicBaaS` in the same process.
Requests are dispatched through handler maps keyed by service and method.

```go
// svc is a service.QuicBaaS in the same process, for example srv.Service()
client, err := quicbaas.NewClient("embedded", quicbaas.WithEmbedded(svc))
```

| Property | Detail |
|----------|--------|
| Network | None; direct function calls |
| Streaming | Served for the methods in the stream handler map |
| TLS | Not applicable |
| Connection pooling | Not applicable |

The address is not dialled with `WithEmbedded()`, but `NewClient` refuses an
empty one. Pass any non-empty string.

### IAM coverage

The embedded dispatch table answers the IAM services an in-process host needs,
including the ones a hosting product depends on most:

| Service | Methods |
|---------|---------|
| `IAM.Tenant` | Create, Get, Update, Delete, List, Provision |
| `IAM.User` | Create, Get, Update, Delete, List, GetByEmail, FindByUsername, AssignRole, RevokeRole, Approve, Reject, ListRoleBindings, AddRoleBinding, RemoveRoleBinding |
| `IAM.Role` | Create, Get, Update, Delete, List, Reconcile |
| `IAM.Policy` | Create, Get, List, Update, Delete, Validate, Test, Simulate, GetEffectivePermissions |
| `IAM.App` | Register, Get, List, Update, Delete, RotateSecret |
| `IAM.Session` | Get, List, Touch, Revoke, RevokeAll, RevokeOthers (`RevokeOther` accepted) |
| `IAM.Admin` | CreateAssignment, GetAssignment, UpdateAssignment, DeleteAssignment, ListAssignments, CheckPermission, StartImpersonation, EndImpersonation, ListActiveImpersonations (`GetActiveImpersonations` accepted) |
| `IAM.PEP` | Check, CheckBatch |
| `IAM.WebAuthn` | ListWebAuthnCredentials, DeleteWebAuthnCredential, DeleteWebAuthnCredentials |
| `IAM.Invite` | GetInvite, ActivateFIDO2Begin, ActivateFIDO2Finish, ActivatePIV |

Groups are not served: there is no `IAM.Group` in the embedded table.

`IAM.Session` and `IAM.Admin` dispatch against the same
`service.SessionManager` and `*iam.AdminManager` the REST and gRPC handlers
use, so every authorization and audit rule **those managers** enforce applies
identically in-process: an impersonation the admin manager would refuse over
gRPC is refused here too.

Over REST, `IAM.Session` `List` first calls `GET /api/v1/iam/sessions`, which
needs no permission and serves only the caller's own sessions. When the server
refuses that call with 403, because the request names another user or the caller
belongs to the system tenant, `List` calls
`GET /api/v1/tenants/{tenant_id}/users/{user_id}/sessions`, which needs
`users:read`, and returns its answer. Every other error is returned at once.

Transport-level gating is a different question. A network transport's
middleware authenticates the caller and puts a `Subject` on the context; the
embedded transport has no middleware, because its caller is the host process
itself. Three consequences:

- **`IAM.Session` is self-scoped whenever a `Subject` is present.** The
  handlers apply the REST ownership rule exactly (see
  `pkg/api/rest/iam_sessions.go`): naming another user's session, or a
  user/tenant that disagrees with the subject, returns a typed
  `*embedded.PermissionDeniedError`. So putting the SDK behind an
  authenticated surface (propagate the subject with
  `auth.SubjectIntoContext`) does not turn the embedded transport into a way
  to read or revoke a third party's sessions. `Get`, `List` and `Touch`
  compare the session with the subject's account and `TenantID`.
- **Every session verb resolves the caller's account.**
  `IAM.Session` `Revoke`, `RevokeAll` and `RevokeOthers`, and `Auth`
  `RevokeSession` and `RevokeAllSessions`, end a session together with its
  access and refresh tokens. Every verb asks the service which account the subject
  is, so a host that binds a subject itself must set `UserID`, or `IDKind` to
  say how `ID` names the account; a subject that names no account gets a
  `*embedded.PermissionDeniedError`, and so does a service token, which names
  no account whatever user its subject names. A tenant given to `RevokeOthers`
  must be the caller's own, or without a `Subject` the one in the kept
  session's record; any other is refused and nothing ends. The verbs that end
  a session need a configured OIDC provider:
  without one they fail and end nothing. Without a `Subject`, `Revoke`,
  `RevokeOthers` and `Auth.RevokeSession` act for the owner in the session's
  record, `RevokeAll` requires both the user and the tenant, and
  `Auth.RevokeAllSessions` is denied.
- **`IAM.Admin` evaluates the route-equivalent permission when a `Subject` is
  present.** Delegated administration is permission-gated over REST by the
  route table (`pkg/api/rest/routes_permissions_generated.go`), e.g.
  `roles:assign` for `POST /api/v1/admin/assignments`. A subject-bound embedded
  call evaluates the same `resource:action` against the policy engine before
  touching the manager, and **fails closed** when no engine is wired.
  Those grants are generic: `users:update` says the caller may update users,
  not that a particular record is theirs — so the handlers additionally bind
  the caller-supplied identifiers that decide *whose* records are touched. An
  omitted value is filled from the subject; a mismatched one returns
  `*embedded.PermissionDeniedError`:

  | Operation | Bound to the subject | Bound for a tenant-scoped subject only |
  |-----------|----------------------|----------------------------------------|
  | `CreateAssignment` | `GrantedBy` (the audit actor) | the granted scope: omitted becomes the subject's tenant instead of a global grant, another tenant is refused |
  | `ListAssignments` | — | the tenant filter |
  | `CheckPermission` | — | the tenant the answer is computed in (`AdminID` stays free: naming the admin being inspected is the point) |
  | `StartImpersonation` | `AdminUserID` | `TenantID` |
  | `EndImpersonation` | — | the session must belong to the subject, in its tenant |
  | `ListActiveImpersonations` | — | the admin id, and results are narrowed to the tenant |

  The right-hand column is skipped for a **system-tenant** subject: the
  system scope is the platform itself, not a tenant named `system`. Only a
  subject bound to the system tenant id is system. A subject with an empty
  tenant id is refused with `*embedded.PermissionDeniedError`.

  `GetAssignment` / `UpdateAssignment` / `DeleteAssignment` are addressed by
  assignment id and are gated on `roles:read` / `roles:assign` /
  `roles:unassign`. The admin manager then checks the record: a tenant-scoped
  subject reaches only an assignment whose `TenantIDs` all name its own tenant,
  and any other id answers `iam.ErrAdminAssignmentNotFound`.
- **A context with no `Subject` is unrestricted**, for every embedded IAM
  handler (tenant, user, role, policy). The host process is the trust boundary. Do not expose
  the embedded transport directly to an untrusted caller.

A host that has not wired the corresponding manager gets a typed
`*embedded.ServiceNotConfiguredError` naming the service, never a nil-pointer
panic.

`IAM.Session/Touch` records activity on a session through
`SessionManager.UpdateActivity`. The server stamps the time, so a
client-supplied timestamp is not carried. With a `Subject` on the context,
touching a session the subject does not own returns
`*embedded.PermissionDeniedError`, the same self-scoping as the other
`IAM.Session` verbs above.

The embedded table also serves `IAM.Audit` (`Query`, `Get`, `Record`,
`RecordAsync`, `Delete`) and `IAM.GDPR` (`GrantConsent`, `WithdrawConsent`,
`GetConsent`, `ListConsents`, `RequestExport`, `GetExportStatus`,
`GenerateExport`, `RequestDeletion`, `CancelDeletion`, `GetDeletionStatus`).
As with the other IAM services, a host that has not wired the manager gets
the typed `*embedded.ServiceNotConfiguredError`.

## TLS Configuration

QuicBaaS requires explicit CA trust. `WithInsecure()` is refused with an
invalid-input error.

### Using Certificate Files

```go
client, err := quicbaas.NewClient("quicbaas.example.com:50051",
    quicbaas.WithTLS(quicbaas.TLSConfig{
        CertFile:   "/path/to/client.crt",
        KeyFile:    "/path/to/client.key",
        CAFile:     "/path/to/ca.crt",
        ServerName: "quicbaas.example.com", // optional
    }),
)
```

| Field | Type | Description |
|-------|------|-------------|
| `CertFile` | string | Client certificate (PEM). Loaded only when `KeyFile` is also set |
| `KeyFile` | string | Client private key (PEM) |
| `CAFile` | string | CA certificate used to verify the server |
| `ServerName` | string | Server name used for certificate verification |

`WithTLS` builds a `tls.Config` with a minimum of TLS 1.3. A certificate or CA
file that cannot be read or parsed returns a `CodeConfiguration` error.

### Using a Custom tls.Config

```go
tlsConfig := &tls.Config{
    Certificates: []tls.Certificate{cert},
    RootCAs:      caCertPool,
    MinVersion:   tls.VersionTLS13,
}

client, err := quicbaas.NewClient("quicbaas.example.com:50051",
    quicbaas.WithTLSConfig(tlsConfig),
)
```

`WithTLSConfig(nil)` returns an invalid-input error.

## Timeout, Keepalive, Retry and Pooling

```go
client, err := quicbaas.NewClient("quicbaas.example.com:50051",
    quicbaas.WithTimeout(30*time.Second),
    quicbaas.WithKeepalive(10*time.Second, 5*time.Second),
    quicbaas.WithRetry(3, 100*time.Millisecond),
    quicbaas.WithMaxRetryBackoff(5*time.Second),
    quicbaas.WithConnectionPool(10, 100),
    quicbaas.WithPoolMaxAge(time.Hour),
    quicbaas.WithPoolHealthInterval(30*time.Second),
)
```

| Setting | Default |
|---------|---------|
| Transport | gRPC |
| Timeout | 30 seconds |
| Keepalive time | 0 (keepalive off) |
| Keepalive timeout | 20 seconds |
| Max retries | 3 |
| Retry backoff | 100 milliseconds, doubling each attempt |
| Max retry backoff | 5 seconds |
| TLS | Off |
| Connection pool | Off |
| Pool min and max size | 5 and 50 |
| Pool max age | 1 hour |
| Pool health interval | 30 seconds, but `NewClient` does not pass it to the pool, so no periodic check runs |

## Option Errors

Options check their inputs. A bad value makes `NewClient` return an
invalid-input error:

| Option | Refused when |
|--------|--------------|
| `WithTimeout(d)` | `d <= 0` |
| `WithKeepalive(time, timeout)` | either value `<= 0` |
| `WithRetry(max, backoff)` | either value negative |
| `WithMaxRetryBackoff(d)`, `WithPoolMaxAge(d)`, `WithPoolHealthInterval(d)` | `d <= 0` |
| `WithUnix(path)` | `path` is empty |
| `WithEmbedded(svc)` | `svc` is nil |
| `WithEmbeddedQRDB(servicers)` | `KV` or `Admin` is nil |
| `WithConnectionPool(min, max)` | `min <= 0` or `max < min` |
| `WithTLSConfig(cfg)` | `cfg` is nil |
| `WithInsecure()` | always |

### Matching an error from go-qrdb: use `errors.As`, not `errors.Is`

`errors.Is(err, someQrdbSentinel)` does **not** compare against that sentinel.
go-qrdb's error type implements `Is` by comparing **codes**: if the target is
also a qrdb error, the answer is `e.Code == target.Code`. Codes are coarse
(`ErrNotFound`, `ErrInvalidInput`, `ErrConflict`), so every qrdb sentinel
sharing a code matches every other one. A check written for "invite not found"
also fires on "user not found" and "tenant not found".

The rules:

- Branch on a **concrete typed error** with `errors.As`. Where a code really is
  the distinguishing fact, read it *after* the type assertion.
- Never introduce a sentinel of a coded type expecting `errors.Is` to separate
  it from its siblings.
- Wrapping with `%w` is unaffected; `errors.As` walks the chain normally.

---

## Authentication

Users sign in with hardware authenticators (WebAuthn, smartcards) or a
federated identity provider. Service accounts use mTLS with a bound access
token. The SDK sends the resulting token as a bearer:

```go
client, err := quicbaas.NewClient("quicbaas.example.com:50051",
    quicbaas.WithTLS(quicbaas.TLSConfig{CAFile: "/path/to/ca.crt"}),
    quicbaas.WithAuthToken(accessToken),
)
```

MCP sends the `WithAuthToken` token too; `WithMCPAuthToken` takes precedence
there. The REST, QUIC, gRPC, Unix and MCP transports refuse a password
login with `PasswordLoginUnsupportedError`.

### Auth client

`client.Security().Auth()` returns an `AuthService`. Its token and session
methods are:

| Method | Purpose |
|--------|---------|
| `Login`, `Logout` | Start and end a session |
| `RefreshToken`, `ValidateToken`, `IntrospectToken` | Token lifecycle and RFC 7662 introspection |
| `BeginFederatedLogin`, `HandleFederatedCallback` | OIDC/OAuth2 login with an external provider |
| `ListProviders`, `GetProvider` | The identity providers configured for a tenant |
| `ListSessions`, `GetSession`, `RevokeSession`, `RevokeAllSessions` | Session management |
| `GetJWKS`, `GetOpenIDConfiguration` | Public keys and OIDC discovery |
| `BeginLogin`, `FinishLogin` | go-qrdb's challenge login |
| `UserByCertificate`, `UserByCertThumbprint`, `PrincipalByCertificate` | Map a client certificate to a user or principal |

It also returns the sub-clients `FIDO2()`, `PIV()`, `Devices()`, `Factors()`
and `AdminFactors()`. The full method list is in [api.md](api.md).

```go
auth := client.Security().Auth()

claims, err := auth.ValidateToken(ctx, accessToken)
if err != nil {
    log.Fatal(err)
}

refreshed, err := auth.RefreshToken(ctx, refreshToken)
```

### mTLS Authentication

| File | Purpose |
|------|---------|
| `client.crt` | Client certificate presented to the server |
| `client.key` | Client private key (mode 0600) |
| `ca.crt` | CA certificate used to verify the server |

Create a test CA and client certificate with OpenSSL:

```bash
openssl req -x509 -newkey rsa:4096 -keyout ca.key -out ca.crt -days 365 -nodes
openssl req -newkey rsa:4096 -keyout client.key -out client.csr -nodes
openssl x509 -req -in client.csr -CA ca.crt -CAkey ca.key -CAcreateserial \
    -out client.crt -days 365
```

### Peer Credentials (Unix Socket)

On Linux the server reads `SO_PEERCRED` from a Unix socket connection. The
kernel supplies the peer's UID, GID and PID, so the client cannot forge them.

The server chooses a verifier from `pkg/api/grpc`:

```go
import grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"

verifier := grpcapi.NewUIDVerifier(1000, 1001) // allow these UIDs
verifier := grpcapi.NewGIDVerifier(100)        // allow this GID
verifier := &grpcapi.RootOnlyVerifier{}
verifier := &grpcapi.AllowAllVerifier{}        // tests only
```

A handler reads the credentials with `grpcapi.PeerCredentialsFromContext(ctx)`,
which returns nil when there are none. The result has `UID`, `GID`, `PID`
and `IsRoot()`.

Peer credentials are read on Linux only. On other platforms the call returns
an error.

### Troubleshooting

| Error | Cause | Fix |
|-------|-------|-----|
| invalid input from `WithInsecure` | Plaintext without CA trust is refused | Use `WithTLS` with a `CAFile`, or `WithTLSConfig` with `RootCAs` |
| `certificate signed by unknown authority` | The CA is not trusted | Check the `CAFile` path |
| `ErrPlaintextBearer` (REST or MCP) | A credential would be sent over `http` | Use `https`, or `WithInsecurePlaintextCredentials()` for local development |
| `PasswordLoginUnsupportedError` | Password login over REST, QUIC, gRPC or Unix | Use a token from WebAuthn, a smartcard or client credentials |
| unauthenticated | The token expired or was revoked | Refresh the token or sign in again |

---

## QRDB Composition

QuicBaaS hands key-value, batch, transaction, MVCC, index, time-series and
vector operations to [go-qrdb](https://github.com/automate-the-things/go-qrdb/blob/main/docs/README.md)
through the go-qrdb SDK client. Each `quicbaasd` process runs one go-qrdb node
in-process, and a clustered deployment embeds a node in each instance. The
server's qrdb client is the node's own SDK client (`node.Client()`).

go-quicbaas never connects to a separate go-qrdb daemon. A config file that
still has a `qrdb:` block, or an environment that sets a `QUICBAAS_QRDB_*`
variable (empty included), is refused with `RemovedKeyError` naming the `qrdb`
key and, for a variable, the variable (`config.RemovedEnvBlocks`).

See [architecture.md](architecture.md) for the transport interface and client
patterns.

---

## Local Dependencies

QuicBaaS uses its sibling projects (go-qrdb, go-quicraft, go-xkms, go-signal,
go-libsignal, go-objstore, go-codec) as tagged Go modules. go-objstore owns all
object storage and go-quicbaas re-exports it. There is no Go workspace and no
`replace` directive for a sibling module. A clone of this repository builds and
tests on its own.

### How resolution works

Every sibling module keeps the module path `github.com/jeremyhahn/<repo>` and
resolves through the module proxy and the checksum database like any
third-party module. Do not set `GOPROXY`, `GOSUMDB`, `GOINSECURE` or `GOFLAGS`
to work around a fetch problem: that also routes every third-party module
around the proxy and turns off checksum verification for all of them.

`GOWORK=off` is the default. A stray `go.work` above the checkout is a mistake;
delete it.

### Local development

`go build`, `go test` and `gopls` work from a plain clone. No sibling checkout
needs to exist on disk.

To take a new version of a sibling, tag it in its own repository and bump the
`require` here (`go get github.com/jeremyhahn/go-qrdb@<tag>`).

### Deployment pins

The go-qrdb, go-xkms and go-quicraft versions in `go.mod` and `sdk/go/go.mod`
are the releases QuicBaaS deploys with. `make check-library-pins` (part of
`make test`) fails on a pseudo-version or a `replace` directive for any of the
three. `make proto-gen` reads go-qrdb's `authz.proto` from the pinned module.

A pin bump is a normal reviewed change.

### Coupled changes across repositories

Land a change that spans this repository and a sibling bottom-up: change the
sibling, tag it, then bump the requirement here. A scratch workspace is never
committed, and nothing on the CI path may depend on one.

### Docker and CI

The integration and e2e images build from the pinned versions in `go.mod`.
Every module resolves without a credential. The Dockerfiles still mount a
`gomodauth` **BuildKit secret** for the download, so the file must exist when a
build starts:

```dockerfile
RUN --mount=type=secret,id=gomodauth \
    set -eu; \
    if [ -f /run/secrets/gomodauth ]; then set -a; . /run/secrets/gomodauth; set +a; fi; \
    go mod download
```

`make stage-gomodauth` creates that file, empty. See
[testing: private modules](../testing/engineering.md#private-modules-in-the-docker-test-builds).

Two rules the test harness depends on:

- **Tracked files are baked into the image; per-run generated material is
  produced by a service inside the stack into a named volume.** Nothing is
  bind-mounted in from the caller. The certificates are generated by the
  `certs-init` service, and every consumer waits for it to complete.
- **A compose `command:` replaces the image's `CMD` entirely.**

### Pinned Dependencies

| Module | Pinned Version | Reason |
|--------|---------------|--------|
| `github.com/armon/go-metrics` | `v0.4.1` (a `replace` in `go.mod`) | Newer versions declare the module as `hashicorp/go-metrics` |

### Build tags

`gms_pure_go` is required for every `CGO_ENABLED=0` build.
`dolthub/go-mysql-server`'s `internal/regex` package ships only
`cgo && !gms_pure_go` and `gms_pure_go` files, so a static build without the
tag fails at link time. The Makefile adds it to `BUILD_TAGS`; the workflows and
Dockerfiles pass it where they build directly.
