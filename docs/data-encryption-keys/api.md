# Data Encryption Keys — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/data-encryption-keys/`.

## Tenant keyring — go-qrdb's DEK service

`Security().TenantDEK()` returns go-qrdb's `transport.DEKClient`
(`quicbaas.DEKClient`) on all six transports; the CLI is
`quicbaas dek tenant`. go-qrdb serves and authorizes every verb. The methods
are in [../go-sdk/api.md](../go-sdk/api.md), and how each transport reaches
the keyring is in [engineering.md](engineering.md).

## Path-addressed keys — retired

The path-addressed DEK surface is retired (row #1653, R4, owner decision
2026-12-09). The server registers no `/api/v1/kms/deks` route and no
`quicbaas_dek_*` MCP tool, the embedded transport registers none of the
eleven methods under `quicbaas.DEK` or `quicbaas.KMS`, and the Go SDK has no
client for them: `Security().DEK()`, `quicbaas.NewDEKClient` and the package
`sdk/go/client/dek` are gone. No transport advertises the `dek` family in its
capabilities report. The TypeScript SDK's `dek` client is the last caller and
goes next; no route answers it.

`TestDEKPathAddressedSurfaceRetired` (`test/integration/cli`) proves it on
REST, QUIC and MCP, and `TestDEKPathAddressedSurfaceRetired_Embedded`
(`test/integration/transport`) on the embedded transport, where each method
answers the transport's `*embedded.UnknownMethodError`.
`TestSecurityServiceHoldsNoPathAddressedDEKAccessor` (`sdk/go`) proves the
accessor is gone.
