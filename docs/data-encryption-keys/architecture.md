# Data Encryption Keys — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-15
> Design, component boundaries and data flow. Feature folder: `docs/data-encryption-keys/`.

Cluster-wide encryption key management for data at rest.

## Status

Production Ready - Full implementation with Raft-based multi-node DEK distribution (requires `raft` build tag).

## Architecture

Two DEK surfaces run side by side until the owner retires the first:

- QuicBaaS's own DEK store (`pkg/service/kms.go`), reached through
  `Security().DEK()` and `quicbaas dek`. It keeps DEKs at caller-chosen paths
  in process memory, so a DEK does not survive a restart.
- go-qrdb's DEK service, re-exported through `sdk/go` as
  `quicbaas.QRDBDEKClient` (go-qrdb's `transport.DEKClient`) and reached
  through `Security().QRDBDEK()`. It is the caller's own per-tenant keyring
  in go-qrdb (`go-qrdb/pkg/dek`): versioned AES-256-GCM keys that never leave
  the server.

```
go-qrdb/pkg/dek/
  └── Keyring             ← per-tenant versioned keyring (status, rotate,
                            retire, encrypt, decrypt, rewrap)
go-qrdb/pkg/service/
  └── DEKService          ← service.DEKServicer over the keyring
go-qrdb/sdk/go/transport/
  └── DEKClient           ← the client, on every go-qrdb SDK transport

go-quicbaas sdk/go
  └── Security().QRDBDEK() → QRDBDEKClient (taken from the client's one
                              go-qrdb SDK client)
```

Every keyring call acts on the caller's own tenant; go-qrdb refuses a
request naming another tenant (`dek.CrossTenantError`), from the system
tenant too. QuicBaaS adds no tenant check and no grant of its own.

Transports of `Security().QRDBDEK()` (go-qrdb v0.30.1-alpha):

| Transport | Behaviour |
|---|---|
| gRPC, Unix | go-qrdb's client; the `WithAuthToken` bearer rides every call as `authorization` metadata |
| Embedded | Served by `QRDBEmbeddedServicers.DEK`, with the tenant named by `transport.ContextWithTenant` bound as go-qrdb's tenant; `Unimplemented` when `DEK` is nil |
| REST, QUIC, MCP | go-qrdb's client when the SDK client has no credential; with one, `Unimplemented`, because go-qrdb's SDK transports there take no credential |
| Any, after `Close` | `Unavailable` |

A quicbaas node does not yet give go-qrdb's server a DEK service
(`WithDEKService`), so on a network node go-qrdb's `TenantDEK*` RPCs answer
`Unimplemented`, and the CLI's embedded wiring sets no
`QRDBEmbeddedServicers.DEK`. Serving it from the node is a later slice of row
#1653 (`docs/plans/1653.md`).

## Overview

The Cluster DEK provides:
- Cluster-wide encryption key management
- Key rotation with version tracking
- Background re-encryption after rotation
- Node synchronization capabilities

## Key Hierarchy

```
Master Key (per node)
    |-- From seal/unseal, in memory only
        |
        +-- seal.EncryptionBarrier wraps Cluster DEK
        |
        +-- Cluster DEK (cluster-wide, in go-qrdb/pkg/dek/)
                |-- Stored encrypted via EncryptionBarrier
                |-- Wraps tenant DEKs via stdlib crypto/aes + crypto/cipher
                    |
                    +-- Tenant DEKs (per tenant, in go-qrdb/pkg/dek/)
                            |-- Envelope encryption, no xkms dependency
```

## SDK Usage

```go
import (
    "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

dek, err := client.Security().QRDBDEK()
if err != nil {
    return err // Unimplemented, Unavailable: see the transport table above
}

// The caller's own keyring; the first encrypt or rotate creates version 1.
sealed, err := dek.TenantDEKEncrypt(ctx, &quicbaas.QRDBTenantDEKEncryptRequest{
    Plaintext: data,
    AAD:       []byte("orders/42"),
})

// Rotation adds a version and keeps old versions decrypting.
status, err := dek.TenantDEKRotate(ctx, &quicbaas.QRDBTenantDEKRequest{})

// Rewrap moves a ciphertext to the current version without its plaintext.
moved, err := dek.TenantDEKRewrap(ctx, &quicbaas.QRDBTenantDEKRewrapRequest{
    Ciphertext: sealed.Ciphertext,
    AAD:        []byte("orders/42"),
})

// Retire destroys an old version's key; the current version is refused.
status, err = dek.TenantDEKRetire(ctx, &quicbaas.QRDBTenantDEKRetireRequest{Version: 1})
```

## Lifecycle

```
Created -> Active -> Deprecated -> Archived
```

1. **Created**: Initial DEK generated
2. **Active**: Current DEK for encryption
3. **Deprecated**: Old version, valid for decryption only
4. **Archived**: No data encrypted with this version

## Configuration

```go
type ClusterDEKConfig struct {
    Algorithm string  // "AES-256-GCM", "ChaCha20-Poly1305"
    KeyBytes  int     // 32 for AES-256

    RotationPolicy struct {
        Enabled       bool
        IntervalHours int  // 720 = 30 days
        AutoReencrypt bool
    }

    Reencryption struct {
        BatchSize   int  // Keys per batch
        Concurrency int  // Parallel workers
        ThrottleMS  int  // Delay between batches
    }
}
```

## Security Considerations

1. **Key Isolation**: DEK wrapped by each node's master key via `seal.EncryptionBarrier`
2. **In-Memory Only**: Unwrapped DEK never persisted
3. **Version Tracking**: All versions tracked for audit
4. **Atomic Rotation**: Rotation is atomic and safe
5. **No xkms Dependency**: Tenant DEK wrapping uses stdlib `crypto/aes` + `crypto/cipher`
6. **Recovery Options**: Multiple recovery mechanisms available

## Multi-Node Features

When built with the `raft` build tag, the ClusterDEKManager provides full multi-node support:

### Raft Integration
- **Dedicated Raft Shard**: KMS/DEK operations run on the platform shard (`PlatformShardID = 1`)
- **Consensus-based Operations**: All DEK operations go through Raft
- **Cluster-wide Rotation**: Coordinated rotation across all nodes

### Node Synchronization
- **Last-sync Tracking**: Per-node synchronization state
- **Join/Leave Handling**: Automatic DEK distribution to new nodes
- **Re-encryption Progress**: Cluster-wide progress tracking

### Supported Operations (via Raft)
- `SetDEK` - Initial DEK setup with cluster distribution
- `RotateDEK` - Coordinated rotation with version tracking
- Background re-encryption with batch processing (configurable batch size and worker count)

### Single-Node Mode
Without the `raft` build tag, operates in single-node mode:
- DEK stored locally in wrapped form
- No distributed synchronization required

## See Also

- [go-qrdb DEK package](https://github.com/jeremyhahn/go-qrdb/tree/main/pkg/dek) - DEK manager implementations
- Per-Database Encryption - Per-tenant, per-database DEK management
- Seal/Unseal - Master key management
- KMS - Key management infrastructure
- Security Overview - Security architecture
