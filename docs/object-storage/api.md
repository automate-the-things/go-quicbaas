# Object Storage — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every operation on every transport, with its permission. Feature folder: `docs/object-storage/`.

## Transports

| Transport | Objects | Backend administration |
|---|---|---|
| REST | Yes | Yes |
| gRPC | `quicbaas.objectstorage.v1.ObjectStorageService` | `quicbaas.objectstorage.v1.ObjectStorageAdmin` |
| QUIC | The REST routes over HTTP/3, on the REST port. See [multiprotocol-api](../multiprotocol-api/architecture.md#quic-sdk-client-only) | as REST |
| MCP | `quicbaas_object_*` tools | `quicbaas_objectstorage_v1_ObjectStorageAdmin_*` tools |
| Unix socket | The same gRPC services | The same gRPC services |
| Embedded | `sdk/go/client/objectstorage` on the embedded transport | `sdk/go/client/objectstorageadmin` |

## Objects

REST paths are under `/api/v1`. MCP names have the prefix `quicbaas_object_`.

| Capability | REST | gRPC method | MCP | Embedded SDK |
|---|---|---|---|---|
| Put | `PUT /objects/{key}` | `PutObject` | `put` | `PutObject` |
| Get | `GET /objects/{key}` | `GetObject` | `get` | `GetObject` |
| Head | `HEAD /objects/{key}` | `HeadObject` | `head` | `HeadObject` |
| Delete | `DELETE /objects/{key}` | `DeleteObject` | `delete` | `DeleteObject` |
| List | `GET /objects/` | `ListObjects` | `list` | `ListObjects` |
| List by tag | `GET /objects/by-tag` | `ListByTag` | `list_by_tag` | `ListByTag` |
| List by tenant | `GET /objects/by-tenant/{tenant}` | `ListByTenant` | `list_by_tenant` | `ListByTenant` |
| Copy | `POST /objects/{key}/copy` | `CopyObject` | `copy` | `CopyObject` |
| Replicate | `POST /objects/{key}/replicate` | `ReplicateObject` | `replicate` | `ReplicateObject` |
| Migrate | `POST /objects/{key}/migrate` | `MigrateObject` | `migrate` | `MigrateObject` |
| Archive | `POST /objects/{key}/archive` | `ArchiveObject` | `archive` | `ArchiveObject` |
| Restore | `POST /objects/{key}/restore` | `RestoreObject` | `restore` | `RestoreObject` |
| Verify | `POST /objects/{key}/verify` | `VerifyObject` | `verify` | `VerifyObject` |
| Read policy | `GET /objects/{key}/policy` | `GetObjectPolicy` | `get_policy` | `GetObjectPolicy` |
| Write policy | `PUT /objects/{key}/policy` | `SetObjectPolicy` | `set_policy` | `SetObjectPolicy` |
| Batch put | `POST /objects/batch` | `BatchPutObjects` | `batch_put` | `BatchPutObjects` |
| Batch get | `POST /objects/batch/get` | `BatchGetObjects` | `batch_get` | `BatchGetObjects` |
| Batch delete | `POST /objects/batch/delete` | `BatchDeleteObjects` | `batch_delete` | `BatchDeleteObjects` |
| Streamed put, get | `MISSING` | `StreamPutObject`, `StreamGetObject` | `MISSING` | `StreamPutObject`, `StreamGetObject` |
| List backends | `GET /object-backends` | `ListBackends` | `list_backends` | `ListBackends` |
| Backend health | `GET /object-backends/{name}/health` | `GetBackendHealth` | `backend_health` | `GetBackendHealth` |
| Tenant usage | `GET /tenants/{tenant}/usage` | `GetObjectStorageTenantUsage` | `tenant_usage` | `GetObjectStorageTenantUsage` |
| Read quotas | `GET /tenants/{tenant}/quotas` | `GetObjectStorageTenantQuotas` | `tenant_quotas` | `GetObjectStorageTenantQuotas` |
| Set quotas | `PUT /tenants/{tenant}/quotas` | `SetObjectStorageTenantQuotas` | `set_tenant_quotas` | `SetObjectStorageTenantQuotas` |

The Go SDK's `ObjectStorage` client works on the MCP and embedded transports
only. MCP has no streams. On REST, gRPC, QUIC and Unix sockets call the server's
own endpoint instead.

### Permissions

| Capability | REST | gRPC, Unix socket and MCP |
|---|---|---|
| Put, get, head, delete | `objstore:put`, `objstore:get`, `objstore:head`, `objstore:delete` | The same |
| List | `objstore:list` | `objstore:list` |
| List by tag, list by tenant | `objstore:get` | `objstore:list` |
| Copy, replicate, migrate, archive, restore, verify | `objstore:put` | `objstore:copy`, `objstore:replicate`, `objstore:migrate`, `objstore:archive`, `objstore:restore`, `objstore:verify` |
| Read policy | `objstore:get` | `objstore:read_policy` |
| Write policy | `objstore:put` | `objstore:write_policy` |
| Batch | `objstore:batch` | `objstore:batch` |
| List backends, backend health | `objstore:read_backend` | `objstore:read_backend` |
| Tenant usage | `tenants:read` | `objstore:tenant_usage` |
| Read quotas | `tenants:read` | `objstore:tenant_quota_read` |
| Set quotas | `tenants:create` | `objstore:tenant_quota_write` |
| Streamed put, get | — | `objstore:put`, `objstore:get` |

### Put and get over REST

A put sends the bytes as the body. An empty body is refused.

| Request header | Meaning |
|---|---|
| `Content-Type` | Stored with the object |
| `X-Tenant-ID` | The caller's own tenant |
| `X-Target-Backend` | Backend to use in place of the primary |
| `X-Shard-ID` | Recorded with the object |
| `X-Checksum-SHA256` | Hex checksum; a mismatch is refused. A value that is not hex is ignored |

Tags go in the `tags` query parameter as a JSON object. The reply is `201` with
`ETag` (`"sha256hex"`), `X-Object-Version` and `X-Object-ID`. A put cannot set
policies; use the policy endpoint.

A get returns the bytes with `ETag`, `X-Object-Version` and `Last-Modified`.
`?metadata=true` changes nothing in the reply: it carries no tags. A head also
returns `X-Object-Status`, `X-Replica-Count` and `X-Tenant-ID`, and no tags
either.

The action is the last part of the path. A `GET` or `PUT` of a key that ends in
`/policy` is therefore read as a policy request for the key before it.

### Request bodies and queries

| Endpoint | Fields |
|---|---|
| `GET /objects/` | Query: `prefix`, `limit` (default 100), `cursor`, `include_tags` |
| `GET /objects/by-tag` | Query: `name` (required), `value`, `limit` (default 100), `cursor` |
| `GET /objects/by-tenant/{tenant}` | Query: `limit` (default 100), `cursor`, `include_tags` |
| `copy` | `destination_key`, `tenant_id`, `overwrite_existing`, `target_backend`; replies `201` |
| `replicate` | `targets`, `priority`, `synchronous` (always synchronous) |
| `migrate` | `target_backend`, `delete_from_source` |
| `archive` | `target_store`, `delete_from_primary` |
| `restore` | `target_backend` |
| `verify` | `stores`, `repair_mismatches` (no effect: verify never repairs) |
| `PUT .../policy` | `replication_policy`, `archive_policy`, `retention_policy` |
| `POST /objects/batch` | `objects`: list of `key`, `value`, `content_type`, `tags`, `target_backend` |
| `POST /objects/batch/get` | `keys`, `include_metadata` |
| `POST /objects/batch/delete` | `keys` |
| `GET /object-backends` | Query: `health=true` adds the health, `type` filters |
| `PUT /tenants/{tenant}/quotas` | `max_storage_bytes`, `max_object_size`, `max_object_count`; zero means no limit |

`value` in a batch is a plain string, so use single puts for binary data. A
batch that is not empty always replies `200`: read `success`, `failed` and each
result.

- `archive` fails, and the object stays active with its primary copy, when the
  copy to `target_store` could not be written or recorded. A `target_store` that
  is the object's current primary is refused with 400.
- `archive` with `delete_from_primary` makes the archive copy the primary before
  it deletes the old one, so the object can still be read and restored.
- `restore` fails, and the object stays archived, when the copy to
  `target_backend` could not be written or recorded.
- `migrate` to the backend that already is the primary changes nothing. With
  `delete_from_source`, the source copy is deleted only after the object's entry
  no longer names it; `DeletedFromSource` tells whether it was deleted.
- `replicate` reports a target that failed in `Results`, not as an error. A
  source that cannot be read in full is an error, and nothing is copied.

Policy fields:

| Policy | Fields |
|---|---|
| `replication_policy` | `enabled`, `min_replicas`, `target_stores`, `mode` (`sync`, `async`, `quorum`), `priority` (1–10) |
| `archive_policy` | `enabled`, `archive_after_days`, `target_store`, `delete_from_primary`, `compression_level` |
| `retention_policy` | `enabled`, `retention_days`, `max_versions`, `delete_after` |

Most JSON replies use Go field names, for example `ObjectID`. A single reply
shape is planned: see [SPEC](../SPEC.md).

### MCP arguments

| Tool | Arguments |
|---|---|
| `quicbaas_object_put` | `key`, `value`, `content_type`, `tenant_id`, `tags`, `target_backend` |
| `quicbaas_object_get` | `key`, `tenant_id`, `include_metadata` |
| `quicbaas_object_list` | `prefix`, `tenant_id`, `limit`, `cursor`, `include_tags` |
| `quicbaas_object_list_by_tag` | `tag_name`, `tag_value`, `tenant_id`, `limit`, `cursor` |

`tools/list` returns the schema of every tool.

## Backend Administration

MCP tools are derived from the gRPC methods; their names have the prefix
`quicbaas_objectstorage_v1_ObjectStorageAdmin_`. The gRPC and MCP permission is `objstore:admin`, and `objstore:read_stats` for statistics.

| Capability | REST | REST permission | gRPC method | MCP |
|---|---|---|---|---|
| Create backend | `POST /admin/object-backends` | `roles:assign` | `CreateBackend` | `CreateBackend` |
| Update backend | `PUT /admin/object-backends/{name}` | `roles:assign` | `UpdateBackend` | `UpdateBackend` |
| Delete backend | `DELETE /admin/object-backends/{name}` | `roles:unassign` | `DeleteBackend` | `DeleteBackend` |
| Enable, disable | `PUT /admin/object-backends/{name}/status` | `roles:assign` | `SetBackendStatus` | `SetBackendStatus` |
| Statistics | `GET /admin/storage/stats` | `roles:read` | `GetStorageStats` | `GetStorageStats` |
| Start garbage collection | `POST /admin/storage/gc` | `roles:assign` | `RunGarbageCollection` | `RunGarbageCollection` |
| Its progress | `GET /admin/storage/gc/progress` | `roles:read` | `GetGarbageCollectionProgress` | `GetGarbageCollectionProgress` |
| Repair an object | `POST /admin/objects/repair` | `roles:assign` | `RepairObject` | `RepairObject` |
| Compact | `POST /admin/object-backends/{name}/compact` | `roles:assign` | `CompactBackend` | `CompactBackend` |

| Request | Fields |
|---|---|
| Create | `name`, `type`, `tier` (required: `hot`, `warm` or `cold`), `config`, `enabled` |
| Update | `config`, `tier` |
| Delete | `migrate_to`, `force`, in the body or the query |
| Status | `enabled` |
| Statistics | Query: `backends`, `tenants` |
| Garbage collection | `backends`, `dry_run`, `aggressive`; replies `202` |
| Progress | Query: `operation_id` |
| Repair | `key`, `source_location`, `timeout_ms` |

- A backend created, changed or deleted here is changed in the memory of that
  server only. Put it in the configuration file to keep it across a restart.
- Deleting a backend that holds objects is refused unless `force` is set, which
  loses the objects. **`migrate_to` moves no object**: for a backend that holds
  objects it is refused as unimplemented, also with `force`, and the backend
  stays registered. Migrate the objects first with the migrate operation.
- Garbage collection accepts only `dry_run: true`, for the system tenant. With
  the built-in backends the run ends as failed, because they do not report when
  an object was written.
- Compaction is refused on every backend.
- Repair copies the source, the primary by default, over each missing or
  different replica. A source that cannot be read in full, or that does not match
  the recorded size and checksum, is refused. When a replica could not
  be written, the reply is not a success and its error names the backend. A
  tenant can repair only its own objects.

### Backend settings and credentials

Each backend type accepts only the settings below. A credential is never sent
in plain text: it is given by a `_secret_ref` setting whose value is the short
name of a secret in the caller's tenant. A caller that names a secret needs
the `secrets:read` permission as well as the one for the backend. The secret
is read when the backend's store is opened and is not stored with the backend.
A plaintext credential, an unknown setting and an `endpoint` that carries user
information (`@`) or a query (`?`) are refused with 400.

| Type | Settings | Secret references |
|---|---|---|
| `local` | `path`, `lifecycleManagerType`, `lifecyclePolicyFile`, `runLifecycle` | none |
| `s3` | `bucket`, `region`, `endpoint`, `forcePathStyle` | `accessKey_secret_ref`, `secretKey_secret_ref` |
| `minio` | `bucket`, `region`, `endpoint` | `accessKey_secret_ref`, `secretKey_secret_ref` |
| `gcs` | `bucket`, `skip_client` | none (ambient credentials) |
| `azure` | `accountName`, `containerName`, `endpoint`, `subscriptionID`, `resourceGroup` | `accountKey_secret_ref` |
| `memory` | none | none |

Example body of a create:

```json
{
  "name": "s3-west",
  "type": "s3",
  "tier": "hot",
  "config": {
    "bucket": "my-bucket",
    "region": "us-west-2",
    "accessKey_secret_ref": "storage/s3-west/access-key",
    "secretKey_secret_ref": "storage/s3-west/secret-key"
  },
  "enabled": true
}
```

Errors of a create or an update that sends settings:

- `400` with code `reference_not_found`: a `_secret_ref` setting names a
  secret that does not exist in the caller's tenant. The message names the
  setting.
- `400`: a plaintext credential, an unknown setting, an endpoint that carries
  a credential, an invalid or empty secret name or an empty secret.
- `403`: the caller does not hold `secrets:read`, or the secrets store denied
  the read.
- `503` with code `reference_unavailable`: the secrets store could not answer,
  or the caller's `secrets:read` permission could not be checked. The request
  can be retried.

The settings and secret references of an update are those of a create, with
the same errors. Only the settings sent are changed.

- A `_secret_ref` setting replaces the plain setting of the same credential.
  A backend that holds several plaintext credentials needs a reference for each
  of them in the same update; an update that leaves one is refused with 400.
- A `_secret_ref` setting with an empty value removes that reference.
- An update that sends settings opens the store again and reads every secret
  the backend names, so it needs `secrets:read` even when it changes only the
  `endpoint`. It is also how a backend takes up a changed secret. When the new
  store cannot be opened, the update fails and the backend keeps the store and
  settings it had.
- A backend's secret references belong to the tenant that set them: an update
  that sends settings for a backend whose references name another tenant's
  secrets is refused with 403.
- An update of the tier alone, and enabling or disabling a backend, keep the
  store open and read no secret.

## Object Transfer

`POST /api/v1/object-transfer/fetch` and `/stream-fetch` (`objstore:get`), and
the MCP tools `quicbaas_object_transfer_fetch` and
`quicbaas_object_transfer_stream_fetch`, are meant to read an object from another
node. They are not usable: REST `/fetch` answers `found: false` and
`/stream-fetch` answers 404 for every object, the MCP tools answer that the
object transfer service is not available, and the gRPC service is not registered.

## Errors

| Condition | Error code | REST status |
|---|---|---|
| No such object or backend | `ErrNotFound` | 404 |
| Destination or backend exists | `ErrAlreadyExists` | 409 |
| Invalid request | `ErrInvalidInput` | 400 |
| Permission, or another tenant named | `ErrForbidden`, `ErrCrossTenantAccess` | 403 |
| Over a quota | `ErrResourceExhausted` | 429 |
| Timed out | `ErrTimeout` | 504 |
| Backend failure | `ErrStorage` | 500 |
| The request's target backend is not registered, or the object is neither active nor archived | `ErrUnavailable` | 500 |
| Archive without a target store | `ErrConfiguration` | 500 |
| Compaction, or `migrate_to` for a backend that holds objects | `ErrUnimplemented` | 500 |
| Object storage is off | — | 503 |
