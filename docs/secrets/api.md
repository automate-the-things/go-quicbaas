# Secrets — API

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Each secrets capability on every transport, with the permission it needs.

## Transports

- **REST**: routes in `pkg/api/rest/routes.go`. A static-secrets
  route runs the request in the tenant named by `X-Tenant-ID` when the header
  names the caller's own tenant, and answers `403` when it names another.
- **gRPC**: service `quicbaas.kms.v1.SecretsManagement` (`api/proto/kms.proto`)
  and `quicbaas.dynamicsecrets.v1.DynamicSecretsService`
  (`api/proto/dynamic_secrets.proto`).
- **QUIC**: the SDK QUIC transport (`sdk/go/transport/quic`) and the CLI's
  `--transport quic` send REST requests over HTTP/3 to the REST port, which
  the embedded go-qrdb node serves. A row marked "as REST" has the REST route
  on QUIC too. The CLI does not reach every one of them; see [cli.md](cli.md).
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
| Store | `POST /api/v1/secrets/{path}` | `StoreSecret` | as REST | `quicbaas_secrets_store` | `Store` | `secrets:write` |
| Ensure (generate on first use) | `POST /api/v1/secrets/{path}/ensure` | `EnsureSecret` | as REST | `quicbaas_secrets_ensure` | `Ensure` | `secrets:write` |
| Get | `GET /api/v1/secrets/{path}` | `GetSecret` | as REST | `quicbaas_secrets_get` | `Get`, `GetWithBytes` | `secrets:read` |
| Get one version | `GET /api/v1/secrets/{path}?version={n}` | `GetSecretVersion` | as REST | `quicbaas_secrets_get` with `version` | `GetVersion` (not on REST, QUIC or MCP, see below) | `secrets:read` |
| List | `GET /api/v1/secrets/` | `ListSecrets` | as REST | `quicbaas_secrets_list` | `List` | `secrets:list` |
| Get by prefix | `GET /api/v1/secrets-prefix/{prefix}` | `GetSecretsByPrefix` | as REST | `quicbaas_secrets_get_prefix` | none | `secrets:read` |
| Watch a prefix | `GET /api/v1/secrets-watch/{prefix}` (SSE) | `WatchSecretsByPrefix` (server stream) | as REST | `quicbaas_secrets_watch` | none | `secrets:read` |
| Delete | `DELETE /api/v1/secrets/{path}` | `DeleteSecret` | as REST | `quicbaas_secrets_delete` | `Delete` | `secrets:delete` |
| Destroy (permanent delete) | `DELETE /api/v1/secrets/{path}?permanent=true` (or `?destroy=true`) | `DeleteSecret` with `permanently_delete` | as REST | `quicbaas_secrets_delete` with `permanently_delete` | none | `secrets:delete` |
| List versions | `GET /api/v1/secrets/{path}?versions=true`; `GET /api/v1/secrets-versions/{path}` | `ListSecretVersions` | as REST | `quicbaas_secrets_versions` | `ListVersions` (not on MCP, see below) | `secrets:read` |
| Rollback | `POST /api/v1/secrets/{path}?action=rollback` | `RollbackSecret` | as REST | `quicbaas_secrets_rollback` | `Rollback` | `secrets:write` |
| Rotate | `POST /api/v1/secrets/{path}?action=rotate` | `RotateSecret` | as REST | `quicbaas_secrets_rotate` | `Rotate` | `secrets:write` |
| Enable / disable | `PUT /api/v1/secrets/{path}/status`; `POST /api/v1/secrets/{path}/enable`; `POST /api/v1/secrets/{path}/disable` | `UpdateSecretStatus` | as REST | `quicbaas_secrets_update_status` | `UpdateStatus` | `secrets:write` |
| Set rotation policy | none | `SetRotationPolicy` | none | `quicbaas_secrets_set_rotation_policy` | `SetRotationPolicy` (not on REST or QUIC) | `secrets:write` |
| Get rotation policy | none | `GetRotationPolicy` | none | `quicbaas_secrets_get_rotation_policy` | `GetRotationPolicy` (not on REST or QUIC) | `secrets:read` |

SDK gaps on a transport:

- On REST and QUIC, the SDK sends `GetVersion`, `SetRotationPolicy` and
  `GetRotationPolicy` through its generic path, and the server has no route
  for them.
- On MCP, the SDK derives the tool names `quicbaas_secrets_get_version` and
  `quicbaas_secrets_list_versions` for `GetVersion` and `ListVersions`; the
  server registers neither. `GetWithBytes` is refused as unimplemented.

## Dynamic secrets

The lease rules are in [dynamic-secrets.md](dynamic-secrets.md).

| Capability | REST | gRPC / Unix (`DynamicSecretsService`) | QUIC | MCP tool | SDK method | Permission |
|---|---|---|---|---|---|---|
| Create role | `POST /api/v1/secrets/dynamic/roles` | `CreateRole` | as REST | `quicbaas_dynamicsecrets_v1_DynamicSecretsService_CreateRole` | `CreateRole` | `dynamic_secrets:role_create` |
| Get role | `GET /api/v1/secrets/dynamic/roles/{name}` | `GetRole` | as REST | `quicbaas_dynamicsecrets_v1_DynamicSecretsService_GetRole` | `GetRole` | `dynamic_secrets:role_read` |
| List roles | `GET /api/v1/secrets/dynamic/roles?prefix=` | `ListRoles` | as REST | `quicbaas_dynamicsecrets_v1_DynamicSecretsService_ListRoles` | `ListRoles` | `dynamic_secrets:role_list` |
| Delete role | `DELETE /api/v1/secrets/dynamic/roles/{name}` | `DeleteRole` | as REST | `quicbaas_dynamicsecrets_v1_DynamicSecretsService_DeleteRole` | `DeleteRole` | `dynamic_secrets:role_delete` |
| Generate credential | `POST /api/v1/secrets/dynamic/credentials/{role}` | `GenerateCredential` | as REST | `quicbaas_dynamicsecrets_v1_DynamicSecretsService_GenerateCredential` | `GenerateCredential` | `dynamic_secrets:generate` |
| Renew lease | `POST /api/v1/secrets/dynamic/leases/{id}/renew` | `RenewLease` | as REST | `quicbaas_dynamicsecrets_v1_DynamicSecretsService_RenewLease` | `RenewLease` | `dynamic_secrets:lease_renew` |
| Revoke lease | `DELETE /api/v1/secrets/dynamic/leases/{id}` | `RevokeLease` | as REST | `quicbaas_dynamicsecrets_v1_DynamicSecretsService_RevokeLease` | `RevokeLease` | `dynamic_secrets:lease_revoke` |
| List leases | `GET /api/v1/secrets/dynamic/leases?prefix=` | `ListLeases` | as REST | `quicbaas_dynamicsecrets_v1_DynamicSecretsService_ListLeases` | `ListLeases` | `dynamic_secrets:lease_list` |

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
| `algorithm` | no | One of the algorithms below, matched without regard to case. Recorded with the secret. |
| `key_id` | no | Recorded with the secret; see [Encryption options](#encryption-options). |
| `tenant_id` | no | Must be the caller's own tenant, or the call is refused as cross-tenant access. It never chooses another tenant's namespace. |

Response: `secret_id`, `version`, `timestamp`.

`expires_at` in `metadata` is an RFC 3339 time; another value is refused. Once
it has passed, no get, list, prefix read or watch returns the secret, its
rotation policy is not performed, and a rotate that keeps the time is refused;
the record stays until it is deleted. A new value stored over a secret that has
a rotation policy keeps the policy.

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
- `GET /api/v1/secrets/` takes `limit` (default 100, 1 to 1000; another
  value is ignored), `prefix` and `cursor`. Response: `secrets`,
  `next_cursor`, `has_more`, `total_count`, `timestamp`. `next_cursor` is
  opaque, and empty on the last page; pass it as `cursor` with the same
  `prefix`. A secret that is there for the whole walk is returned once. A
  malformed `cursor` is refused. gRPC, Unix and MCP take the prefix as the key
  `prefix` of `filter`; no other key is applied.
- `GET /api/v1/secrets-prefix/{prefix}` takes `include_data` (default true;
  `false` leaves the data out), and `limit` and `cursor` (as above). A
  disabled secret, and one that cannot be read, is left out.
- `GET /api/v1/secrets-versions/{path}` returns every version that is still
  kept; `limit` and `cursor` have no effect. Response: `versions`, `next_cursor`, `has_more`, `timestamp`.

### Watch

`GET /api/v1/secrets-watch/{prefix}` answers a Server-Sent Events stream. It
starts from the current state: `start_version` must be 0 or absent, and another
number is refused. Each event is a `SecretChange`: `path`, `change_type`
(`created`, `updated` or `deleted`), `data`, `metadata`, `version`,
`timestamp`. A secret that expires is reported as `deleted`. The server
compares the prefix once a second, so changes closer together than that can
arrive as one event.

### Change a secret

| Request | Body | Response |
|---|---|---|
| `POST /api/v1/secrets/{path}?action=rotate` | `data`, `metadata` | `secret_id`, `old_version`, `new_version`, `timestamp` |
| `POST /api/v1/secrets/{path}?action=rollback` | `version` | `secret_id`, `new_version`, `timestamp` |
| `PUT /api/v1/secrets/{path}/status` | `status`: `enabled`, `disabled` or `deleted` | `secret_id`, `old_status`, `new_status`, `timestamp` |
| `POST /api/v1/secrets/{path}/enable`, `.../disable` | none | as for `PUT .../status` |
| `DELETE /api/v1/secrets/{path}` | none; `permanent=true` or `destroy=true` deletes permanently | `secret_id`, `deleted`, `timestamp` |

A `POST /api/v1/secrets/{path}` with no `action`, or with an `action` the
server does not know, is a Store.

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

`algorithm` and `key_id` are recorded with the secret and returned as
`algorithm` and `key_identifier`. They do not change how the server stores the
value: at rest, the node's seal barrier encrypts it.

Data-encryption key identifiers (`pkg/secrets/dekid.go`): `dek:global`,
`dek:tenant:{tenant-id}`, and `dek:tenant:{tenant-id}:db:{db-name}`. The
format of a go-xkms key identifier is documented in
[go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/backends/README.md).

## Errors

REST errors use the flat body described in
[Error Handling](../multiprotocol-api/api.md#error-handling).

| Status | When |
|---|---|
| `400` | Missing path, empty or invalid data, invalid algorithm, invalid `version`, invalid Ensure spec, `expires_at` that is not an RFC 3339 time, a malformed `cursor`, a non-zero `start_version` |
| `403` | Permission denied, or a tenant other than the caller's in `X-Tenant-ID` or `tenant_id`; reading a disabled secret, whichever version |
| `404` | Secret, version, role or lease not found; an expired secret; an unknown `PUT` sub-resource |
| `409` | A store, a rotate or a status change that kept losing to concurrent writes |
| `412` | Secrets require a configured seal: `seal.enabled` is not `true`, or `seal.strategy` is empty or `none` |
| `500` | The secrets service is not available, or an internal error |
| `503` | The dynamic-secrets capability is not configured, or the store cannot be read |

Without a configured seal, every static-secrets request that reads a value,
lists secrets or writes one is refused with `412`. Delete, permanent delete and
listing the versions of one secret still work.

`SetRotationPolicy` (gRPC, Unix and MCP) also fails its precondition when it
enables a policy and the server has no scheduler, or the secret has no recorded
generation spec.

## See also

- [cli.md](cli.md): the command line
- [architecture.md](architecture.md): encryption and storage design
- [user.md](user.md): tasks
