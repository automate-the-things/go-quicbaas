# Data Encryption Keys — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-11
> Implementation contract for the DEK surface. Feature folder:
> `docs/data-encryption-keys/`.

## Exported surface

Two DEK surfaces reach users through `sdk/go`:

- **go-qrdb's per-tenant keyring** — the DEK service. go-qrdb's
  `transport.DEKClient` is re-exported as `quicbaas.QRDBDEKClient` (a type
  alias, with its `QRDBTenantDEK*` request and response types), reached by
  `Security().TenantDEK()` on every transport. On the embedded transport the
  node's own keyring is wired in (`QRDBEmbeddedServicers.DEK`, from
  `Server.GetQRDBDEKServicer`). Status, rotate, retire, encrypt, decrypt and
  rewrap; every call acts on the caller's own tenant. The CLI is
  `quicbaas dek tenant`.
  Over REST (`sdk/go/transport/rest/qrdb_dek_client.go`) every verb carries
  the tenant bearer-hop guard: the platform bearer is never sent on a non-https
  hop, nor across a redirect to http or to another host:port. Encrypt, decrypt
  and rewrap also carry the secret-hop guard: their only allowed hop is the
  configured https origin, and no redirect is followed. A refusal is a
  non-retryable `CodeForbidden` error, and nothing reaches the network.
  MCP (`sdk/go/transport/mcp/qrdb_dek_client.go`) holds the same rules. Every
  verb sends the platform bearer, on the session's initialize too, so every
  verb refuses a non-https endpoint before the session starts, and every hop of
  its initialize, authenticate and tool call must be https to the configured
  host. Encrypt, decrypt and rewrap follow no redirect, even to the same host.
  A refusal is a non-retryable `CodeForbidden` error wrapping
  `*mcp.DEKHopError`, which names the verb and the reason, never the data.
- **QuicBaaS's own path-addressed DEK store** — `quicbaas.DEKClient`
  (`sdk/go/client/dek`), reached by `Security().DEK()`. It is a **parallel
  implementation** of the keyring above and is removed on the owner's word;
  until then the bare name `DEKClient` keeps naming it. Eleven methods:

| Method | Purpose |
|---|---|
| `CreateDEK` | Create a data encryption key at a path |
| `GetDEK` | Read a DEK's metadata |
| `ListDEKs` | Enumerate DEKs |
| `DeleteDEK` | Remove a DEK |
| `RotateDEK` | Generate a new version of a DEK |
| `GetDEKStatus` | Report a DEK's state and AEAD usage |
| `SetDefaultDEK` | Nominate the DEK used when none is named |
| `SetDEKSafety` | Engage the safety interlock (AEAD usage limits) |
| `ClearDEKSafety` | Release the per-DEK limits |
| `StartReencryption` | Refused with not-implemented (validates the request and tenant; rewrites nothing) |
| `GetReencryptionProgress` | Report re-encryption state (idle; no operation runs) |

The rest of this page is about the path-addressed store.

A DEK is addressed by **path**, not by id. No transport serves the store any
more (row #1653, R4): the path-addressed CLI verbs, the gRPC `DEKManagement`
service, the `quicbaas_dek_*` MCP tools, the `/api/v1/kms/deks` REST
routes and the embedded transport's `quicbaas.DEK/*` and `quicbaas.KMS/*DEK`
routes are retired, and no capabilities report advertises the `dek` family.
The SDK's `Security().DEK()` is retired next, and over the embedded
transport it already answers unknown method; the store itself stays until
the owner's word removes it.

## The safety interlock

An AEAD key is only safe for a bounded number of encryptions (nonce reuse and
the bytes-per-key bound). `SetDEKSafety` sets that bound for one DEK —
`max_operations`, `max_bytes` and a `warning_percent` — in the server's AEAD
safety tracker (`pkg/service/aead_safety.go`); `ClearDEKSafety` drops the
per-DEK bound back to the server default.

- Each use the tracker counts against the DEK (`RecordDEKEncrypt`) counts
  against the bound. Past the warning percentage a warning is logged and
  counted; the use that reaches the bound is **refused** (`AEAD limit
  exceeded`), and every later use is refused too.
- **Rotation is the remedy, not one of the guarded uses.** `RotateDEK` gives a
  new key version whose usage starts at zero, so the DEK is usable again under
  the same bound. Rotating is never refused by the interlock.
- `GetDEKStatus` reports the usage the interlock counts (`usage_count`,
  `bytes_used`).

The interlock is state on the server, not a CLI flag, so it holds against
every path to the key, the API included. What it bounds today:

- **It is `AEADSafetyTracker`'s per-DEK bound for a path-addressed DEK.**
- **No QuicBaaS verb encrypts under a path-addressed DEK.** The store
  (`pkg/service/kms.go`) has no encrypt verb, and no production path calls
  `RecordDEKEncrypt`, so nothing counts a use against the bound today.
- **go-qrdb's tenant keyring, which does the real encryption, has no
  per-version use cap.** Its encrypt and rewrap are served by go-qrdb (by the
  node itself on the network transports), so a cap there is go-qrdb's to add;
  a QuicBaaS-side cap would not cover those transports.

## Re-encryption is not implemented

`StartReencryption` validates the request and the caller's tenant, then refuses
with `ErrNotImplemented` (`Unimplemented` over gRPC). No data is rewritten, and
`GetReencryptionProgress` reports an idle state because no operation runs.
Anything automating rotation must therefore:

- **Not retire or delete an old DEK version while data is still under it.**
  Rotation leaves existing records on the version they were written with.
- **Use the tenant keyring rewrap (go-qrdb) to move a ciphertext.** `Rewrap`
  re-encrypts one tenant keyring ciphertext under the current version; it is
  the way to migrate tenant keyring data today.

## Persistence and key layout

DEKs live under the barrier. A sealed barrier means DEKs are unreadable, which
means data encrypted under them is unreadable: that chain is the point. See
[`../barrier/architecture.md`](../barrier/architecture.md).

The wrapping key is the KMS's; see [`../kms/`](../kms/architecture.md). A DEK is
never stored in the clear.

## Error semantics and fail-closed paths

- A DEK operation against a **sealed** barrier fails; it does not queue and does
  not degrade to an unencrypted path.
- A use past a path-addressed DEK's safety bound is refused with an AEAD-limit error. It is a
  distinct error from a permission denial — do not treat them alike, because
  the remedy (rotate the DEK) is different.
- A re-encryption request is refused with not-implemented and leaves every
  record under its existing version. It writes nothing.

## Configuration

DEK behaviour is configured under the KMS block; there is no separate `dek:`
section. See [`../kms/engineering.md`](../kms/engineering.md). Like most blocks
in this repository, it is **config-file only** — `pkg/config/loader.go` reads
one explicit list of environment variables and no DEK key appears in it.

## Test strategy

- `pkg/service/kms_dek_interlock_test.go` proves the tracker's accounting:
  set-safety, refusal at the bound, rotation back to zero usage and
  clear-safety. It drives the tracker calls an encrypt path would make; it
  does not prove a refused encryption, because no QuicBaaS verb encrypts
  under a path-addressed DEK.
- The REST hop guards are proven by
  `sdk/go/transport/rest/qrdb_dek_client_test.go`
  (`TestQRDBDEKClient_SecretVerbsRefusePlaintext`,
  `TestQRDBDEKClient_BearerNeverSentOverPlaintext`,
  `TestQRDBDEKClient_RefusesRedirects`, `TestQRDBDEKClient_HTTPSRoundTrip`)
  and by `TestTenantDEK_REST_SendsPlatformBearer` (over TLS) and
  `TestTenantDEK_REST_RefusesPlaintextHTTP` in `sdk/go/qrdb_dek_client_test.go`.
- The MCP hop guard is proven by
  `sdk/go/transport/mcp/qrdb_dek_hop_test.go` (`TestDEKHop_PlainEndpointRefused`,
  `TestDEKHop_RedirectToPlainRefused`, `TestDEKHop_RedirectToForeignHostRefused`,
  `TestDEKHop_DataVerbSameHostRedirectRefused`, `TestDEKHop_HTTPSRoundTrip`,
  `TestDEKHop_RefusalIsForbidden`), each over all six verbs where it applies,
  and by `TestTenantDEK_MCP_SendsBearer` (over TLS) and
  `TestTenantDEK_MCP_RefusesPlaintextHTTP` in `sdk/go/qrdb_dek_client_test.go`.
- `TestDEKPathAddressedSurfaceRetired` (`test/integration/cli`) proves the
  path-addressed surface is retired (R4): every `/api/v1/kms/deks` request of
  an authenticated system admin answers 404 on REST and QUIC, and a
  `tools/call` of each former `quicbaas_dek_*` tool answers unknown tool on
  MCP. The `test/integration/dek` suite that drove those routes is deleted
  with them.
- The keyring re-export is proven by `sdk/go/qrdb_dek_reexport_test.go`,
  `sdk/go/qrdb_embedded_dek_test.go` and `cmd/quicbaas/embedded_qrdb_test.go`
  (rotation on a real node's keyring).
- `TestDEKTenantKeyring` (`test/integration/cli/dek_tenant_test.go`) drives
  `quicbaas dek tenant` on every enabled transport in a fresh tenant: the
  tenant admin rotates and retires, and a tenant operator (go-qrdb's Operator
  role) encrypts, decrypts and rewraps, since go-qrdb's Admin role holds no
  data-encryption grant.
  It proves rotate, encrypt, decrypt and rewrap against the node's own
  keyring; that a wrong AAD is refused and the current version cannot be
  retired; and that after retirement a ciphertext under the retired version is
  unreadable while its rewrapped copy opens.
- Any test that deletes a DEK must assert that data encrypted under it becomes
  unreadable. A test that only asserts the delete returned success proves
  nothing about the property the feature exists for.

## Observability

DEK operations are auditable events — creation, rotation, deletion and safety
changes in particular. See [`../audit-logging/`](../audit-logging/user.md).
