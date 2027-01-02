# Data Encryption Keys — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract for the DEK surface. Feature folder:
> `docs/data-encryption-keys/`.

## Exported surface

One DEK surface reaches users through `sdk/go`: the tenant keyring.

### Tenant keyring

go-qrdb's per-tenant keyring is the DEK service. go-qrdb's
`transport.DEKClient` is re-exported as `quicbaas.DEKClient`, with
`QRDBDEKClient` a second name for it (type aliases, with the `QRDBTenantDEK*`
request and response types), reached by
`Security().TenantDEK()` on every transport. On the embedded transport the
node's keyring is wired in as `QRDBEmbeddedServicers.DEK`, from
`Server.QRDBDEKServicer`, which checks the seal on every call. The verbs are
status, rotate, retire, encrypt, decrypt and rewrap; every call acts on the
caller's own tenant. The CLI is `quicbaas dek tenant`. go-qrdb owns the
keyring itself; see
[go-qrdb's tenant DEK engineering page](https://github.com/automate-the-things/go-qrdb/blob/main/docs/tenant-dek/engineering.md).

Hop guards:

- **REST and QUIC** (`sdk/go/transport/rest/qrdb_dek_client.go`): every verb
  carries the tenant bearer-hop guard: the platform bearer is never sent on a
  non-https hop, nor across a redirect to http or to another host:port.
  Encrypt, decrypt, rewrap, rotate and retire also carry the secret-hop
  guard: their only allowed hop is the configured https origin, and no
  redirect is followed. A refusal is a non-retryable `CodeForbidden` error,
  and nothing is sent on the refused hop.
- **MCP** (`sdk/go/transport/mcp/qrdb_dek_client.go`): every verb sends the
  platform bearer, on the session's initialize too, so every verb refuses a
  non-https endpoint before the session starts, and every hop of its
  initialize, authenticate and tool call must be https to the configured
  host. Encrypt, decrypt and rewrap follow no redirect, even to the same
  host. A refusal is a non-retryable `CodeForbidden` error wrapping
  `*mcp.DEKHopError`, which names the verb and the reason, never the data.
- **gRPC and Unix**: go-qrdb's gRPC client, with the platform bearer as
  authorization metadata on each call.

### Path-addressed DEK store

QuicBaaS's own store (`pkg/service/kms.go`) is a parallel implementation of the
keyring. No transport and no Go SDK client reaches it (row #1653): the CLI
verbs, the gRPC `DEKManagement` service, the `quicbaas_dek_*` MCP tools, the
`/api/v1/kms/deks` REST routes, the embedded transport's `quicbaas.DEK/*` and
`quicbaas.KMS/*DEK` routes and the Go SDK's `Security().DEK()` are retired, and
no capabilities report advertises the `dek` family (see [api.md](api.md)). The
TypeScript SDK's `dek` client is the last caller, answered by no route, and is
retired next. The store itself stays until go-qrdb serves the safety interlock
too; its removal is approved for then ([SPEC.md](../SPEC.md)). Its eleven
`KMSService` methods:

| Method | Purpose |
|---|---|
| `CreateDEK` | Create a data encryption key at a path |
| `GetDEK` | Read a DEK's metadata |
| `ListDEKs` | Enumerate DEKs |
| `DeleteDEK` | Remove a DEK |
| `RotateDEK` | Generate a new version of a DEK |
| `GetDEKStatus` | Report a DEK's state and AEAD usage |
| `SetDefaultDEK` | Nominate the DEK used when none is named |
| `SetDEKSafety` | Set the per-DEK AEAD usage limits |
| `ClearDEKSafety` | Release the per-DEK limits |
| `StartReencryption` | Refused with not-implemented (validates the request and tenant; rewrites nothing) |
| `GetReencryptionProgress` | Report re-encryption state (idle; no operation runs) |

A DEK is addressed by **path**, scoped to the caller's tenant. The rest of
this page is about this store.

## The safety interlock

An AEAD key is only safe for a bounded number of encryptions (nonce reuse and
the bytes-per-key bound). `SetDEKSafety` sets that bound for one DEK
(`max_operations`, `max_bytes` and a `warning_percent`) in the AEAD safety
tracker (`pkg/service/aead_safety.go`); `ClearDEKSafety` drops the per-DEK
bound back to the default.

- Each use counted against the DEK (`RecordDEKEncrypt`) counts against the
  bound. From the warning percentage on, each use logs a warning; the use that
  reaches the bound is refused with an AEAD safety limit error, and every
  later use is refused too.
- **Rotation is the remedy, not one of the guarded uses.** `RotateDEK` gives a
  new key version whose usage starts at zero. Rotating is never refused by
  the interlock.
- `GetDEKStatus` reports the usage the interlock counts (`usage_count`,
  `bytes_used`).

What it bounds:

- **No verb encrypts under a path-addressed DEK.** The store has no encrypt
  verb, and no production path calls `RecordDEKEncrypt`, so nothing counts a
  use against the bound.
- **go-qrdb's tenant keyring, which does the real encryption, has no
  per-version use cap.** A cap there is go-qrdb's to add.

## Re-encryption is not implemented

`StartReencryption` validates the request and the caller's tenant, then refuses
with `ErrNotImplemented`. No data is rewritten, and `GetReencryptionProgress`
reports an idle state because no operation runs. To move a tenant keyring
ciphertext to the current version, use the keyring's rewrap.

## Persistence

The path-addressed store is an in-process map (`dekStore` in
`pkg/service/kms.go`). It holds each DEK's generated key material as is, not
wrapped by a KMS key, and keeps nothing on disk: every DEK is lost when the
process exits.

The tenant keyring is go-qrdb's: one record in the tenant's own store, under
the tenant's barrier (see [architecture.md](architecture.md)).

## Configuration

No configuration key or environment variable governs either surface.

## Test strategy

- `pkg/service/kms_dek_interlock_test.go` proves the tracker's accounting:
  set-safety, refusal at the bound, rotation back to zero usage and
  clear-safety. It drives the tracker calls an encrypt path would make.
- The REST hop guards are proven by
  `sdk/go/transport/rest/qrdb_dek_client_test.go`
  (`TestQRDBDEKClient_SecretVerbsRefusePlaintext`,
  `TestQRDBDEKClient_BearerNeverSentOverPlaintext`,
  `TestQRDBDEKClient_RefusesRedirects`,
  `TestQRDBDEKClient_MutatingVerbsRefuseSameOrigin303`,
  `TestQRDBDEKClient_HTTPSRoundTrip`) and by
  `TestTenantDEK_REST_SendsPlatformBearer` and
  `TestTenantDEK_REST_RefusesPlaintextHTTP` in `sdk/go/qrdb_dek_client_test.go`.
- The MCP hop guard is proven by
  `sdk/go/transport/mcp/qrdb_dek_hop_test.go` (`TestDEKHop_PlainEndpointRefused`,
  `TestDEKHop_RedirectToPlainRefused`, `TestDEKHop_RedirectToForeignHostRefused`,
  `TestDEKHop_DataVerbSameHostRedirectRefused`, `TestDEKHop_HTTPSRoundTrip`,
  `TestDEKHop_RefusalIsForbidden`) and by `TestTenantDEK_MCP_SendsBearer` and
  `TestTenantDEK_MCP_RefusesPlaintextHTTP` in `sdk/go/qrdb_dek_client_test.go`.
- The gRPC and Unix bearer and the embedded tenant binding are proven by
  `TestTenantDEK_GRPCAndUnix_SendPlatformBearer` and the
  `TestTenantDEK_Embedded*` tests in `sdk/go/qrdb_dek_client_test.go`.
- `TestDEKPathAddressedSurfaceRetired` (`test/integration/cli`) proves that
  no `/api/v1/kms/deks` route is served on REST and QUIC and that no
  `quicbaas_dek_*` tool is served on MCP.
  `TestDEKPathAddressedSurfaceRetired_Embedded` (`test/integration/transport`)
  proves it on the embedded transport.
- The keyring re-export is proven by `sdk/go/qrdb_dek_reexport_test.go`,
  `sdk/go/qrdb_embedded_dek_test.go` and `cmd/quicbaas/embedded_qrdb_test.go`
  (rotation on a real node's keyring).
- `TestDEKTenantKeyring` (`test/integration/cli/dek_tenant_test.go`) drives
  `quicbaas dek tenant` on every enabled transport in a fresh tenant: the
  tenant admin rotates and retires, and a tenant operator (go-qrdb's Operator
  role) encrypts, decrypts and rewraps, since go-qrdb's Admin role holds no
  data-encryption grant. It proves that a wrong AAD is refused, that the
  current version cannot be retired, and that after retirement a ciphertext
  under the retired version is unreadable while its rewrapped copy opens.
- Any test that deletes or retires a key must assert that data encrypted
  under it becomes unreadable.
