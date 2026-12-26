# Credentials — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

Named credentials are go-qrdb's versioned credential service. go-qrdb owns
the store, the strategies, versioning, grace periods and garbage
collection; its design is in
[go-qrdb's credentials architecture](https://github.com/automate-the-things/go-qrdb/blob/main/docs/credentials/architecture.md).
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
        ├── mcp ─────────► qrdb_credential_* tools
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
| gRPC | quicbaasd registers go-qrdb's `qrdb.v1.QRDBService` and points its credential servicer at the node's credential service through a proxy. With no credential service published, every credential RPC returns `UNIMPLEMENTED`. |
| Unix socket | The same gRPC server on `server.unix.socket`. |
| MCP | The `qrdb_credential_*` tools QuicBaaS registers (submit, strategy, delete, list, rotate, retrieve_version, list_versions, gc_expired). Store and retrieve have no tool on the QuicBaaS MCP server. |
| Embedded | The SDK calls the credential servicer given in `WithEmbeddedQRDB(QRDBEmbeddedServicers{Credential: ...})` in process. |

On gRPC, the Unix socket and MCP each RPC or tool is checked against its
`credentials:*` permission; the table is in [API](api.md).

## Which credential service a node serves

A direct credential call always reaches the node's system credential
service, whatever tenant the caller carries.

| Node state | Credential service | Strategy |
|---|---|---|
| Unsealed data plane | Built over the node's persistent barrier, together with the ceremony service | `barrier` |
| Bootstrap ceremony window | In-memory service for interactive PIN submission | `manual` |

Credentials are a sealed-window exclusion: no credential route is
reachable before the node is unsealed.

`quicbaasd init --credential-strategy` (`manual` or `barrier`, default
`barrier`) is recorded in the init marker. The served strategy comes from
the table above.

## Lease guard on generated credentials

Dynamic secrets store each credential they generate as a named credential
called `dynamic-<id>`, resolved as `credential://dynamic-<id>`. The direct
credential API wraps the node's credential service so that:

- the value and the versions of a generated credential are readable only
  while its lease is active. The lease is checked on every read, so the
  credential is unreadable from the moment its lease expires or is revoked;
- a direct submit, store, rotate or delete of a generated credential is
  refused. Only its generator and its lease's teardown change it. A name
  the guard cannot classify is refused too;
- a name that only looks generated, such as `dynamic-config`, or a
  `dynamic-<id>` the service never minted, is passed through unchanged.

The generators themselves, the tenant routing of their writes and the
lease lifecycle are in [Dynamic Secrets](../secrets/dynamic-secrets.md).
