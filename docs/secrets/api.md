# Secrets — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Each secrets capability on every transport, with the permission it needs.

## Transports

- **REST**: routes in `pkg/api/rest/routes.go`. Every secrets route runs the
  request in the tenant named by `X-Tenant-ID` when the header names the
  caller's own tenant, and answers `403` when it names another.
- **gRPC**: service `quicbaas.kms.v1.SecretsManagement` (`api/proto/kms.proto`)
  and `quicbaas.dynamicsecrets.v1.DynamicSecretsService`
  (`api/proto/dynamic_secrets.proto`).
- **QUIC**: the SDK QUIC transport (`sdk/go/transport/quic`) and the CLI's
  `--transport quic` send the REST request over HTTP/3. This repository has no
  HTTP/3 listener, so the QUIC column is `MISSING` on the server side.
- **MCP**: tools in `pkg/api/mcp/tools_secrets.go`,
  `pkg/api/mcp/tools_secrets_ensure.go` and
  `pkg/api/mcp/dynamic_secrets_tools.go`.
- **Unix socket**: the gRPC server on the socket set by `server.unix.socket`,
  so every gRPC row is also the Unix row.
- **Embedded SDK**: `sdk/go/client/secrets` (`Security().Secrets()`) and
  `sdk/go/client/dynamicsecrets` (`Security().DynamicSecrets()`). The SDK
  method runs on whichever transport the client was built with; the embedded
  transport registers every method below under `quicbaas.Secrets/<Method>` and
  `quicbaas.DynamicSecrets/<Method>`; `GetWithBytes` runs as
  `quicbaas.Secrets/GetData`.
- **Permission**: `resource:action` from
  `pkg/api/rest/routes_permissions_generated.go`,
  `pkg/api/grpc/authz_mapping.go` and `pkg/api/mcp/authz_qrdb.go`. The
  `secrets:*` permissions are go-qrdb's tenant-scoped family.

## Static secrets

`{path}` is the secret path, for example `database/prod`. It may contain `/`.

| Capability | REST | gRPC / Unix (`SecretsManagement`) | QUIC | MCP tool | SDK method | Permission |
|---|---|---|---|---|---|---|
| Store | `POST /api/v1/secrets/{path}` | `StoreSecret` | MISSING | `quicbaas_secrets_store` | `Store` | `secrets:write` |
| Ensure (generate on first use) | `POST /api/v1/secrets/{path}/ensure` | `EnsureSecret` | MISSING | `quicbaas_secrets_ensure` | `Ensure` | `secrets:write` |
| Get | `GET /api/v1/secrets/{path}` | `GetSecret` | MISSING | `quicbaas_secrets_get` | `Get`, `GetWithBytes` | `secrets:read` |
| Get one version | `GET /api/v1/secrets/{path}?version={n}` | `GetSecretVersion` | MISSING | `quicbaas_secrets_get` with `version` | `GetVersion` (MISSING on REST and MCP, see below) | `secrets:read` |
| List | `GET /api/v1/secrets/` | `ListSecrets` | MISSING | `quicbaas_secrets_list` | `List` | `secrets:list` |
| Get by prefix | `GET /api/v1/secrets-prefix/{prefix}` | `GetSecretsByPrefix` | MISSING | `quicbaas_secrets_get_prefix` | MISSING | `secrets:read` |
| Watch a prefix | `GET /api/v1/secrets-watch/{prefix}` (SSE) | `WatchSecretsByPrefix` (server stream) | MISSING | `quicbaas_secrets_watch` | MISSING | `secrets:read` |
| Delete | `DELETE /api/v1/secrets/{path}` | `DeleteSecret` | MISSING | `quicbaas_secrets_delete` | `Delete` | `secrets:delete` |
| Destroy (permanent delete) | `DELETE /api/v1/secrets/{path}?permanent=true` (or `?destroy=true`); `POST /api/v1/secrets/{path}?action=destroy` | `DeleteSecret` with `permanently_delete` | MISSING | `quicbaas_secrets_delete` with `permanently_delete` | MISSING | `secrets:delete` (DELETE), `secrets:write` (POST) |
| List versions | `GET /api/v1/secrets/{path}?versions=true`; `GET /api/v1/secrets-versions/{path}` | `ListSecretVersions` | MISSING | `quicbaas_secrets_versions` | `ListVersions` (MISSING on MCP, see below) | `secrets:read` |
| Rollback | `POST /api/v1/secrets/{path}?action=rollback` | `RollbackSecret` | MISSING | `quicbaas_secrets_rollback` | `Rollback` | `secrets:write` |
| Rotate | `POST /api/v1/secrets/{path}?action=rotate` | `RotateSecret` | MISSING | `quicbaas_secrets_rotate` | `Rotate` | `secrets:write` |
| Enable / disable | `PUT /api/v1/secrets/{path}/status`; `POST /api/v1/secrets/{path}/enable`; `POST /api/v1/secrets/{path}/disable` | `UpdateSecretStatus` | MISSING | `quicbaas_secrets_update_status` | `UpdateStatus` | `secrets:write` |
| Set rotation policy | MISSING | `SetRotationPolicy` | MISSING | `quicbaas_secrets_set_rotation_policy` | `SetRotationPolicy` (MISSING on REST) | `secrets:write` |
| Get rotation policy | MISSING | `GetRotationPolicy` | MISSING | `quicbaas_secrets_get_rotation_policy` | `GetRotationPolicy` (MISSING on REST) | `secrets:read` |

SDK gaps on a transport:

- On REST, the SDK sends `GetVersion`, `SetRotationPolicy` and
  `GetRotationPolicy` through its generic path, and the server has no route
  for them.
- On MCP, the SDK derives the tool names `quicbaas_secrets_get_version` and
  `quicbaas_secrets_list_versions` for `GetVersion` and `ListVersions`; the
  server registers neither.

## Dynamic secrets

The lease rules are in [dynamic-secrets.md](dynamic-secrets.md).

| Capability | REST | gRPC / Unix (`DynamicSecretsService`) | QUIC | MCP tool | SDK method | Permission |
|---|---|---|---|---|---|---|
| Create role | `POST /api/v1/secrets/dynamic/roles` | `CreateRole` | MISSING | `quicbaas_dynamic_secrets_create_role` | `CreateRole` | `dynamic_secrets:role_create` |
| Get role | `GET /api/v1/secrets/dynamic/roles/{name}` | `GetRole` | MISSING | `quicbaas_dynamic_secrets_get_role` | `GetRole` | `dynamic_secrets:role_read` |
| List roles | `GET /api/v1/secrets/dynamic/roles?prefix=` | `ListRoles` | MISSING | `quicbaas_dynamic_secrets_list_roles` | `ListRoles` | `dynamic_secrets:role_list` |
| Delete role | `DELETE /api/v1/secrets/dynamic/roles/{name}` | `DeleteRole` | MISSING | `quicbaas_dynamic_secrets_delete_role` | `DeleteRole` | `dynamic_secrets:role_delete` |
| Generate credential | `POST /api/v1/secrets/dynamic/credentials/{role}` | `GenerateCredential` | MISSING | `quicbaas_dynamic_secrets_generate` | `GenerateCredential` | `dynamic_secrets:generate` |
| Renew lease | `POST /api/v1/secrets/dynamic/leases/{id}/renew` | `RenewLease` | MISSING | `quicbaas_dynamic_secrets_renew_lease` | `RenewLease` | `dynamic_secrets:lease_renew` |
| Revoke lease | `DELETE /api/v1/secrets/dynamic/leases/{id}` | `RevokeLease` | MISSING | `quicbaas_dynamic_secrets_revoke_lease` | `RevokeLease` | `dynamic_secrets:lease_revoke` |
| List leases | `GET /api/v1/secrets/dynamic/leases?prefix=` | `ListLeases` | MISSING | `quicbaas_dynamic_secrets_list_leases` | `ListLeases` | `dynamic_secrets:lease_list` |

## REST requests and responses

Authenticate with `Authorization: Bearer <token>`. Request and response field
names are the JSON names of the types in `pkg/service/kms_types.go`.

### Store

`POST /api/v1/secrets/{path}` answers `201`.

| Body field | Required | Meaning |
|---|---|---|
| `data` | yes | A JSON string is base64-decoded; a JSON object is stored as its JSON text. |
| `description` | no | Free text. |
| `metadata` | no | String map. |
| `algorithm` | no | One of the algorithms below, matched without regard to case. |
| `key_id` | no | go-xkms key to encrypt with. |
| `tenant_id` | no | Must be the caller's own tenant, or the call is refused as cross-tenant access. It never chooses another tenant's namespace. |

Response: `secret_id`, `version`, `timestamp`.

### Ensure

`POST /api/v1/secrets/{path}/ensure` returns the secret at `{path}` if it
exists, and otherwise generates, stores and returns a random value. Exactly
one concurrent caller gets `generated: true`.

| Body field | Required | Meaning |
|---|---|---|
| `length` | yes | Positive number of random bytes (digits for `numeric`). |
| `encoding` | yes | `base64`, `hex`, `numeric` or `raw`. |
| `tenant_id` | no | As for Store. |

Response: `secret_id`, `data` (the value, base64-encoded),
`generated`, `version`, `timestamp`. A stored secret whose recorded length or
encoding differs from the request is refused, and its value is not returned.

### Get and list

- `GET /api/v1/secrets/{path}` takes `version` (0 or absent for the latest).
  Response: `secret_id`, `version`, `data`, `metadata`, `created_at`,
  `timestamp`, `algorithm`, `key_identifier`.
- `GET /api/v1/secrets/` takes `prefix`, `cursor` and `limit` (default 100,
  1 to 1000; another value is ignored). Response: `secrets`, `next_cursor`,
  `has_more`, `total_count`, `timestamp`.
- `GET /api/v1/secrets-prefix/{prefix}` takes `include_data` (default true;
  `false` leaves the data out), `limit` and `cursor`.
- `GET /api/v1/secrets-versions/{path}` takes `limit` and `cursor`.
  Response: `versions`, `next_cursor`, `has_more`, `timestamp`.

### Watch

`GET /api/v1/secrets-watch/{prefix}` answers a Server-Sent Events stream. It
takes `start_version`. Each event is a `SecretChange`: `path`, `change_type`
(`created`, `updated` or `deleted`), `data`, `metadata`, `version`,
`timestamp`.

### Change a secret

| Request | Body | Response |
|---|---|---|
| `POST /api/v1/secrets/{path}?action=rotate` | `data`, `metadata` | `secret_id`, `old_version`, `new_version`, `timestamp` |
| `POST /api/v1/secrets/{path}?action=rollback` | `version` | `secret_id`, `new_version`, `timestamp` |
| `PUT /api/v1/secrets/{path}/status` | `status`: `enabled`, `disabled` or `deleted` | `secret_id`, `old_status`, `new_status`, `timestamp` |
| `POST /api/v1/secrets/{path}/enable`, `.../disable` | none | as for `PUT .../status` |
| `DELETE /api/v1/secrets/{path}` | none; `permanent=true` or `destroy=true` deletes permanently | `secret_id`, `deleted`, `timestamp` |

A `POST /api/v1/secrets/{path}` with no `action`, or an `action` other than
`rotate`, `rollback` or `destroy`, is a Store.

### Dynamic secrets

| Request | Body | Answer |
|---|---|---|
| `POST /api/v1/secrets/dynamic/roles` | `name`, `generator_type`, `config` (string map), `default_ttl`, `max_ttl` (durations such as `1h`) | `201`: `name`, `generator_type`, `config`, `default_ttl`, `max_ttl`, `created_at`, `timestamp` |
| `GET /api/v1/secrets/dynamic/roles` | none | `roles`, `count`, `timestamp` |
| `DELETE /api/v1/secrets/dynamic/roles/{name}` | none | `success`, `deleted_at`, `timestamp` |
| `POST /api/v1/secrets/dynamic/credentials/{role}` | `ttl` (optional) | `201`: `credential_id`, `username`, `password`, `secret`, `lease_id`, `lease_ttl`, `lease_expiry`, `renewable`, `timestamp` |
| `POST /api/v1/secrets/dynamic/leases/{id}/renew` | `increment` (optional) | `lease_id`, `lease_ttl`, `lease_expiry`, `renew_count`, `renewed_at`, `timestamp` |
| `DELETE /api/v1/secrets/dynamic/leases/{id}` | none | `success`, `revoked_at`, `timestamp` |
| `GET /api/v1/secrets/dynamic/leases` | none | `leases` (`lease_id`, `path`, `ttl`, `expiry`, `renewable`, `renew_count`, `metadata`), `count`, `timestamp` |

A dynamic-secrets route answers `503` when the capability is not configured.

## Encryption options

| Algorithm | Key size |
|---|---|
| `AES-128-GCM` | 128-bit |
| `AES-192-GCM` | 192-bit |
| `AES-256-GCM` | 256-bit, the default (`secrets.DefaultAlgorithm`) |
| `CHACHA20-POLY1305` | 256-bit |
| `XCHACHA20-POLY1305` | 256-bit |

Any other `algorithm` is refused with `400`.

Data-encryption key identifiers (`pkg/secrets/dekid.go`): `dek:global`,
`dek:tenant:{tenant-id}`, and `dek:tenant:{tenant-id}:db:{db-name}`. A
`key_id` names a go-xkms key; its format is documented in
[go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/backends/README.md).

## Errors

REST errors use the flat body described in
[Error Handling](../multiprotocol-api/api.md#error-handling).

| Status | When |
|---|---|
| `400` | Missing path, empty or invalid data, invalid algorithm, invalid `version`, invalid Ensure spec |
| `403` | Permission denied, or a tenant other than the caller's in `X-Tenant-ID` or `tenant_id` |
| `404` | Secret, version, role or lease not found; an unknown `PUT` sub-resource |
| `500` | The secrets service is not available, or an internal error |
| `503` | The dynamic-secrets capability is not configured |

## See also

- [cli.md](cli.md): the command line
- [architecture.md](architecture.md): encryption and storage design
- [user.md](user.md): tasks
