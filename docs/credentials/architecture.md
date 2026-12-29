# Credentials — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-27

Named credentials are go-qrdb's versioned credential service. go-qrdb owns
the store, the strategies, versioning, grace periods and garbage
collection; its design is in
[go-qrdb's credentials architecture](https://github.com/jeremyhahn/go-qrdb/blob/main/docs/credentials/architecture.md).
This page covers what QuicBaaS adds: which credential service a node
serves, how each transport reaches it, and the lease guard on credentials
that dynamic secrets generate.

Certificates are not part of this feature; see
[Certificate Authority](../certificate-authority/architecture.md).

## Data path

```text
quicbaas credential <verb>
        │
        ▼
Security().Credentials()              Go SDK, one client per transport
        │
        ├── rest / quic ──► go-qrdb REST routes /v1/credentials/...
        ├── grpc / unix ──► qrdb.v1.QRDBService Credential* RPCs
        ├── mcp ─────────► go-qrdb's qrdb_credential_* tools
        └── embedded ────► the credential servicer passed to WithEmbeddedQRDB
        │
        ▼
leaseGuardedCredentialServicer        lease check on generated credentials
        │
        ▼
go-qrdb versioned credential service  (barrier or manual strategy)
```

## How each transport is served

| Transport | Served by |
|---|---|
| REST | go-qrdb's own REST handlers on the QuicBaaS REST listener. QuicBaaS mounts no credential route of its own. |
| QUIC | The same REST routes over HTTP/3. go-qrdb's REST server serves them on the REST port; see [QUIC](../multiprotocol-api/architecture.md#quic-sdk-client-only). |
| gRPC | go-qrdb's `qrdb.v1.QRDBService` on the node's gRPC listener. |
| Unix socket | The same gRPC service on `server.unix.socket`. The embedded go-qrdb node serves the socket when REST, gRPC or MCP is enabled; with all three off, quicbaasd serves it from its own gRPC server. |
| MCP | go-qrdb's own `qrdb_credential_*` tools, one for each of the ten methods. |
| Embedded | The SDK calls the credential servicer given in `WithEmbeddedQRDB(QRDBEmbeddedServicers{Credential: ...})` in process. |

The network transports reach the node's credential service through a proxy
that resolves it on every call. While no credential service is published,
every credential call answers unimplemented.

Each call is checked against its `credentials:*` permission; the table is in
[API](api.md).

## Which credential service a node serves

A direct credential call reaches the node's system credential service,
whatever tenant the caller carries. The one exception is a read of a
credential that dynamic secrets generated for the caller's tenant: it is
read from that tenant's own barrier-backed store.

| Node configuration | Credential service | Strategy |
|---|---|---|
| `seal.enabled: true`, node unsealed | The node's own service, over its barrier | `barrier` |
| `seal.enabled: false` (the default) | An in-memory service; its values are lost when the node stops | `manual` |

Credentials are a sealed-window exclusion: no credential route is
reachable before the node is unsealed.

`quicbaasd init --credential-strategy` (`manual` or `barrier`, default
`barrier`) is recorded in the init marker. The served strategy comes from
the table above.

## Lease guard on generated credentials

Dynamic secrets store each credential they generate as a named credential
called `dynamic-<id>`, resolved as `credential://dynamic-<id>`. The direct
credential API wraps the node's credential service so that:

- the value of a generated credential, current or earlier, is readable only
  while its lease is active. The lease is checked on every read, so the
  credential is unreadable from the moment its lease expires or is revoked;
- a direct submit, store, rotate or delete of a credential generated in the
  system tenant is refused. Only its generator and its lease's teardown
  change it. A generated name whose lease cannot be looked up is refused
  too. A credential generated for another tenant is in that tenant's store,
  which a direct write does not reach;
- a name that only looks generated, such as `dynamic-config`, or a
  `dynamic-<id>` the service never minted, is passed through unchanged;
- listing names, listing versions, `gc` and the strategy are not checked
  against a lease. They return no value.

The generators themselves, the tenant routing of their writes and the
lease lifecycle are in [Dynamic Secrets](../secrets/dynamic-secrets.md).
