# Data Encryption Keys — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/data-encryption-keys/`.

Encryption key management for data at rest.

## One served surface

go-qrdb's keyring is the only DEK surface served. The path-addressed store
stays in the tree, reached by no transport and no Go SDK client.

- **go-qrdb's per-tenant keyring**, re-exported. go-qrdb owns it: key
  generation, versions, wrapping, tenant isolation and the permission check.
  See [go-qrdb's tenant DEK architecture](https://github.com/automate-the-things/go-qrdb/blob/main/docs/tenant-dek/architecture.md).
- **The path-addressed DEK store** (`pkg/service/kms.go`), held in process
  memory with no persistence. See [engineering.md](engineering.md).

## Architecture

```
go-qrdb (embedded node)
  └── DEK service: per-tenant keyring, versioned AES-256-GCM keys,
      never leaving the server; HTTP /v1/dek/* and the qrdb.v1 gRPC RPCs

go-quicbaas
  ├── sdk/go: Security().TenantDEK() → quicbaas.DEKClient
  │     (alias of go-qrdb's sdk/go/transport.DEKClient)
  │     ├── gRPC, Unix: the go-qrdb SDK client's DEK(), with the caller's bearer
  │     ├── embedded: the node's DEK servicer, bound to the caller's tenant
  │     └── REST, QUIC, MCP: a hop to go-qrdb's DEK service on the server
  ├── pkg/server: QRDBDEKServicer serves go-qrdb's DEK servicer and checks
  │     the seal on every call
  └── cmd/quicbaas: quicbaas dek tenant status|rotate|retire|encrypt|decrypt|rewrap
```

go-quicbaas adds no permission, tenant check or key handling of its own on
this path. Every call acts on the caller's own tenant: go-qrdb refuses a
request naming another tenant with `PermissionDenied`, from the system
tenant too, and authorizes each verb with its own `dek` permission.

## SDK Usage

```go
dek, err := client.Security().TenantDEK()
if err != nil {
    return err
}

// The first rotate (or encrypt) creates the keyring; each later rotate adds a version.
status, err := dek.TenantDEKRotate(ctx, &quicbaas.QRDBTenantDEKRequest{})

sealed, err := dek.TenantDEKEncrypt(ctx, &quicbaas.QRDBTenantDEKEncryptRequest{
    Plaintext: []byte("record"),
    AAD:       []byte("orders/42"),
})

// Re-encryption of one ciphertext under the current version.
moved, err := dek.TenantDEKRewrap(ctx, &quicbaas.QRDBTenantDEKRewrapRequest{
    Ciphertext: sealed.Ciphertext,
    AAD:        []byte("orders/42"),
})

// Destroys an old version's key; the current version is refused.
status, err = dek.TenantDEKRetire(ctx, &quicbaas.QRDBTenantDEKRetireRequest{Version: 1})
```

The keyring cannot know where ciphertexts are stored: rewrap everything
sealed under a version before retiring it.

## Lifecycle

A tenant's keyring is a list of versions, each with a creation time and,
once retired, a retirement time.

1. **No keyring**: a tenant that never rotated or encrypted has no versions;
   the first rotate or encrypt creates version 1.
2. **Current**: each rotate adds a version and makes it current; encrypt
   seals under it.
3. **Earlier**: a version that is no longer current still decrypts; rewrap
   moves a ciphertext from it to the current version.
4. **Retired**: retire destroys an earlier version's key; its ciphertexts no
   longer open. The current version cannot be retired.

## Where the keyring lives

go-qrdb (`pkg/dek`, at the pinned tag) keeps the keyring as one record in
the tenant's own store, so it has the tenant's at-rest protection and
replication with no second mechanism: a dedicated-isolation tenant's record
is under the tenant's own barrier, a prefix tenant's under the system
barrier, a sealed tenant's keyring is unreachable, and so is a deleted
tenant's. A barrier configured with protection `none` stores the record in
plaintext. The keyring's keys are independent random keys, not the
barrier's epochs. It holds no key material between calls, so a rotation or
retirement on one node is in force on every node at the next call.

## Security Considerations

1. **Keys never leave the server**: the verbs take and return data, never a
   key.
2. **Tenant isolation is go-qrdb's**: a request naming another tenant is
   refused, from the system tenant too.
3. **Sealed node**: go-quicbaas's server refuses every DEK call while sealed.
4. **AAD binding**: AAD given to encrypt must be given unchanged to decrypt
   and rewrap.
5. **Bearer hops**: the REST and MCP clients never send the platform bearer
   over a non-https hop or across a redirect to another host; the data
   verbs, and rotate and retire on REST, follow no redirect at all
   ([engineering.md](engineering.md)).

## See Also

- [engineering.md](engineering.md) - the exported surface and the
  path-addressed store's contract
- [api.md](api.md) - every capability on every transport
- [user.md](user.md) - operator guide
- [cli.md](cli.md) - `quicbaas dek` and `quicbaas dek tenant`
- [go-sdk api.md](../go-sdk/api.md) - `DEKClient`
