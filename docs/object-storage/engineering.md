# Object Storage — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: surface, configuration, invariants, errors. Feature folder: `docs/object-storage/`.

## Packages

| Package | Content |
|---|---|
| `pkg/service` | `ObjectStorageService` and the admin service: the one implementation behind every transport |
| `pkg/catalog` | `CatalogManager`, `BackendManager`, `WorkerManager`, `EncryptionManager`, entry and policy types |
| `pkg/objectstore` | `Store` and its adapter `QrdbStore` over go-qrdb's object-storage engine |
| `pkg/config` | `ObjectStoreResolver` and the `object_storage` settings |
| `pkg/security` | `ObjStoreAdapter`, which presents an object store as a go-xkms storage backend |

## Configuration

| Key | Default | Meaning |
|---|---|---|
| `object_storage.enabled` | `false` | Turns object storage on. The environment variable is `QUICBAAS_OBJECTSTORAGE_ENABLED` |
| `object_storage.primary_backend` | — | Backend for objects stored without a target backend |
| `object_storage.backends.<name>.type` | — | `local`, `s3`, `minio`, `gcs`, `azure` or `memory` |
| `object_storage.backends.<name>.config` | — | Provider settings, passed to go-qrdb's object-storage engine as they are |
| `object_storage.backends.<name>.description` | — | Free text |

Object storage is on when `enabled` is true or a backend is configured. With
`enabled: true` and no backends the server creates one in-memory backend named
`default`; its objects are lost at restart.

```yaml
object_storage:
  enabled: true
  primary_backend: hot
  backends:
    hot:
      type: local
      config:
        path: /var/lib/quicbaas/objects
    archive:
      type: s3
      config:
        bucket: example-archive
        region: us-east-1
```

There are no settings for default policies, tenants, shards, nodes, compression
or encryption. Policies are set per object and quotas per tenant, both through
the [API](api.md).

### Primary Backend

The server resolves the primary backend once, at startup:

| Configuration | Result |
|---------------|--------|
| `primary_backend` names a configured backend | That backend is primary |
| `primary_backend` names anything else | Startup refused: `UnknownPrimaryBackendError` |
| Unset, exactly one backend | That backend is primary |
| Unset, several backends | Startup refused: `PrimaryBackendUnresolvedError`, which lists them |

A request's target backend always wins over the primary.

### Provider Build Tags

`local` and `memory` are always available. The other providers need the storage
tag of the same provider at build time. Without it, opening the backend returns
`ObjStoreUnsupportedProviderError`.

## Invariants

- A tenant reaches only its own keys. The tenant comes from the request context;
  a request that names another tenant is refused.
- The catalog entry is written after the bytes and removed before them, so an
  entry never points at bytes that were not written.
- An entry and its indexes change in one atomic batch.
- The keys of the OCI registry are not reachable through the object verbs.
- An overwrite replaces the object. There is no version history.
- Garbage collection never deletes: only dry runs start.

## Errors

| Error code | When | REST status |
|---|---|---|
| `ErrNotFound` | No such object or backend | 404 |
| `ErrAlreadyExists` | Copy destination exists and overwrite is off; backend name taken | 409 |
| `ErrInvalidInput` | Empty key, empty body, bad checksum | 400 |
| `ErrForbidden`, `ErrCrossTenantAccess` | Another tenant named, or a reserved key | 403 |
| `ErrResourceExhausted` | Quota exceeded | 429 |
| `ErrTimeout` | Operation timed out | 504 |
| `ErrUnavailable` | Target backend not registered, or the object is neither active nor archived | 500 |
| `ErrConfiguration` | Archive without a target store | 500 |
| `ErrStorage`, others | Backend or catalog failure | 500 |

## Access Control

Access is checked by permission on each transport; the permissions are in
[api.md](api.md). There are no per-object access lists. For roles and policies
see [authorization](../authorization/).

REST and gRPC do not ask for the same permission on every verb: REST asks for
`objstore:put` on every object action, and for `roles:*` permissions on the
backend and maintenance routes.

## Encryption

A server writes object bytes as it receives them. `EncryptionManager` and the
re-encrypt worker exist in `pkg/catalog`, but no put on a configured backend uses
them, and no configuration key turns them on. Use a backend that encrypts at
rest, or encrypt before you store.

The CLI's persistent embedded store is the exception: it is always encrypted
(`encryptingStore` in `pkg/catalog/encrypting_store.go`). The encryption metadata
precedes the ciphertext in the stored object. This format serves the embedded
store on disk only, and is replaced when objects are stored through go-qrdb. See
[cli.md](cli.md#embedded-store).

## Key Storage

`security.NewObjStoreAdapter` wraps a `Store` so that go-xkms can keep its key
records in it. It is a library call; no configuration key turns it on.

Backups have their own storage settings: see
[backup-restore](../backup-restore/).
