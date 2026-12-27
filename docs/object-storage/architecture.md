# Object Storage — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/object-storage/`.

## Overview

An object has a key that says what it is, and a catalog entry that says where it
is stored. The object-storage service writes the bytes to one backend and
records the location in the catalog. Copies on other backends are recorded in
the same entry.

```
 REST / gRPC / MCP / embedded
            │
            ▼
   ObjectStorageService            tenant scope, quotas, checksums, policies
      │                 │
      ▼                 ▼
 CatalogManager     BackendManager
 (go-qrdb)          (one Store per backend, over go-qrdb's object-storage engine)
      ▲                 ▲
      └── WorkerManager ┘          replication, archive, verify, retention, re-encrypt
```

The catalog and the backend registry are kept in this repository today. The
[Storage clean-up](../SPEC.md#storage-clean-up) section of the SPEC moves them
to go-qrdb and go-objstore.

## Layer Ownership

| Operation | Service layer (`pkg/service`) | Catalog (`pkg/catalog`) | Backend (`pkg/objectstore`) |
|---|---|---|---|
| Put, get, head, delete, copy, batch | Validates the request, binds the tenant, scopes the key; put checks quotas | Holds the entry: locations, checksum, tags | Reads, writes and deletes the bytes |
| List by prefix, tag, tenant | Binds the tenant | Reads its indexes | Not called |
| Replicate, migrate, archive, restore, verify | Binds the tenant, copies between backends | Records locations and the primary store | Source and target are read and written |
| Policies, usage, quotas | Binds the tenant; quotas are held in memory | Policies are part of the entry; usage is counted from the index | Not called |
| Backend administration | Checks that a tenant is bound; backends are shared by the platform | `BackendManager` registers backends and checks their health | One `Store` per backend |
| Garbage collection | System tenant only, dry run only | Supplies the referenced locations | Must report object ages; see [Garbage collection](#garbage-collection-and-compaction) |

Buckets, multipart upload, pre-signed URLs and rename do not exist.

## Catalog

The catalog lives in the server's go-qrdb node. A server without that node
refuses to start object storage with `ErrCatalogNeedsQRDB`.

An entry (`catalog.CatalogEntry`) holds the key, tenant, object ID, version,
size, SHA-256 checksum, content type, tags, primary store and its location,
replica and archive locations, the replication, archive and retention policies,
status and timestamps (Unix nanoseconds). The status is `active`, `pending`,
`archived` or `deleted`.

| Key prefix | Content |
|---|---|
| `cat:` | The entry |
| `idx:{store,tenant,checksum,status,tag,encryption}:` | Secondary indexes |
| `pend:` | Pending markers |

An entry and its index records are written in one atomic batch. The work queues
of the background workers are held in memory: a restart loses what is queued.

Usage is counted by walking the index when it is asked for. No statistics are
stored.

## Backends

`catalog.BackendManager` holds one `objectstore.Store` per configured backend. A
`Store` puts, gets, deletes and lists by key, over go-qrdb's object-storage
engine. Each write reads the whole object into memory first, streamed uploads
included.

`local` and `memory` are in every binary. `s3`, `gcs`, `azure` and `minio` are
present only when the binary is built with their storage tag; without it the
backend fails with `ObjStoreUnsupportedProviderError`. A backend that fails to
register at startup is logged as a warning and the server continues without it.

A health check lists a prefix that does not exist, with a 5 second limit.

## Data Flow

### Put

1. Bind the tenant and scope the key.
2. Check the tenant's quotas.
3. Choose the backend: the request's target backend, else the primary backend.
4. Compute the SHA-256 checksum and compare it with the client's, if given.
5. Write the bytes to the backend under a generated reference.
6. Write the catalog entry. If that fails and certainly did not commit, the
   bytes are removed again.
7. Delete the copies that an overwrite replaced.
8. Queue replication when the object has an asynchronous policy with target
   stores.

The service does not compress or encrypt the bytes. Protection at rest is what
the backend, its bucket or its disk provides. TLS protects them in transit.

### Get

The service reads the entry, refuses an object that is neither active nor
archived, and reads from the primary store. When the primary **backend is not
registered** on this server, it reads from a replica instead. A read error on a
registered primary is returned; there is no failover for it.

### Delete

The catalog entry is removed first, then every copy. A delete is immediate and
permanent. There is no soft delete and no version history.

### Replicate, migrate, archive, restore, verify

These run inside the request, whatever the request says about being synchronous.

| Operation | What it does |
|---|---|
| Replicate | Copies to each target that lacks the object. Status is `completed`, or `partial` when a target failed |
| Migrate | Replicates to one backend, makes it primary, and deletes the source copy when asked |
| Archive | Copies to `target_store`, marks the object archived, and deletes the primary copy when asked. The entry keeps the deleted copy as its primary, so the object can then be neither read nor restored. The result of the copy is not checked first. The target store is required in practice: no default can be configured |
| Restore | Copies from the entry's primary store to the target or the primary backend and marks the object active. Refused when the object is not archived |
| Verify | Reads every copy and compares size and checksum. It reports a mismatch and never repairs it; use the admin repair operation |

## Policies

A policy is stored on the object's entry.

| Policy | Fields | Effect |
|---|---|---|
| Replication | `enabled`, `min_replicas`, `target_stores`, `mode`, `priority` | Applied when the object is written |
| Retention | `enabled`, `retention_days`, `max_versions`, `delete_after` | The retention worker scans every hour and deletes expired objects |
| Archive | `enabled`, `archive_after_days`, `target_store`, `delete_from_primary`, `compression_level` | Stored only. No scan archives an object by age |

## Background Workers

Each worker has 2 goroutines, polls every second, takes up to 10 tasks and
retries a task 3 times.

| Worker | Work it receives |
|---|---|
| Replication | Tasks queued by a put with an asynchronous policy, highest priority first |
| Retention | Its own hourly scan |
| Archive, verify | None: nothing queues a task for them |
| Re-encrypt | None: nothing queues a task for it. It is registered only when the KMS is configured |

The server stops the workers first, then the backends, then the catalog, and
then the go-qrdb node. An embedder that drives the managers itself must keep
that order, because each worker reads the catalog while it runs.

## Tenant Isolation

Every object verb reads the caller's tenant from the request context
(`objectStorageTenant`). A caller may name only its own tenant; any other name
is refused. A request with no tenant is refused with `MissingTenantError`. There
is no single-tenant mode.

The catalog stores a tenant's key as `tenant/{tenant}/{key}`. Two tenants can
each store `docs:report.pdf` without overwriting each other. A key that only
another tenant holds is not found, and a listing contains only the caller's own
objects. Keys in replies have no prefix.

The system tenant acts on the platform scope and uses stored keys as they are,
for example `tenant/tenant-acme/docs:report.pdf`. It cannot name a tenant in the
request.

Backends are shared by the platform. Creating, updating, deleting, enabling and
disabling one requires a bound tenant and the permission; listing backends and
reading their health have no tenant check in the service.

### Quotas

A tenant can have limits on total bytes, object size and object count. Zero
means no limit. A put over a limit is refused before anything is written. The
limits are kept in memory on the server that received them: they are lost at
restart and other nodes do not see them.

## Garbage Collection and Compaction

Garbage collection looks for objects on a backend that no catalog entry refers
to. Only a dry run is accepted, because each node's view could miss another
node's objects on a shared backend. A backend must report when an object was
written; the go-qrdb engine does not, so a run on the built-in backends ends as
failed with an error that says so.

Compaction is refused as unimplemented on every backend.

## Metrics

| Metric | Labels |
|---|---|
| `quicbaas_objectstorage_objects_put_total`, `quicbaas_objectstorage_objects_get_total`, `quicbaas_objectstorage_objects_deleted_total` | — |
| `quicbaas_objectstorage_bytes_written_total`, `quicbaas_objectstorage_bytes_read_total` | — |
| `quicbaas_objectstorage_operation_duration_seconds` | `operation` |
| `quicbaas_objectstorage_operation_errors_total` | `operation`, `error_type` |
| `quicbaas_objectstorage_admin_backends_created_total`, `quicbaas_objectstorage_admin_backends_deleted_total` | — |
| `quicbaas_objectstorage_admin_gc_operations_total`, `quicbaas_objectstorage_admin_repairs_total`, `quicbaas_objectstorage_admin_compactions_total` | — |
| `quicbaas_objectstorage_admin_operation_duration_seconds` | `operation` |
| `quicbaas_objectstorage_admin_operation_errors_total` | `operation`, `error_type` |
