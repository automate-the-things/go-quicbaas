# KMS — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/kms/`.

Keys, algorithms, crypto operations and backends come from go-xkms and are
documented there:
[Key Management — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/api.md).
This page lists how QuicBaaS serves the `quicbaas.KMS` and `quicbaas.Crypto`
services on each transport, and which permission each needs.

## How to read the tables

- **REST and QUIC** — the method and path the SDK sends. The QUIC transport
  sends the same REST request over HTTP/3.
- **gRPC and Unix** — the method on proto service
  `quicbaas.kms.v1.KeyManagement` or `quicbaas.kms.v1.Crypto`. The Unix
  transport is gRPC over a Unix socket.
- **MCP** — the tool the SDK calls.
- **Embedded** — the in-process route `quicbaas.KMS/<Method>` or
  `quicbaas.Crypto/<Method>`.
- **Permission** — the `resource:action` the server checks on the REST route.
  MCP tools check their own `resource:action`, which can differ (for example
  `quicbaas_kms_backend_status` needs `backends:read`).
- `MISSING` means the transport does not serve the capability.

## `quicbaas.KMS` — keys

SDK package `sdk/go/client/kms`.

| Capability | REST and QUIC | gRPC and Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|
| Generate key | `POST /api/v1/kms/keys` | `GenerateKey` | `quicbaas_kms_generate_key` | `GenerateKey` | `keys:create` |
| Import key | `POST /api/v1/kms/keys/import` | `ImportKey` | `quicbaas_kms_import_key` | `ImportKey` | `keys:create` |
| Get key | `GET /api/v1/kms/keys/{name}` | `GetKey` | `quicbaas_kms_get_key` | `GetKey` | `keys:get` |
| List keys | `GET /api/v1/kms/keys` | `ListKeys` | `quicbaas_kms_list_keys` | `ListKeys` | `keys:get` |
| Get public key | `GET /api/v1/kms/keys/{name}/public` | `GetPublicKey` | `quicbaas_kms_get_public_key` | `GetPublicKey` | `keys:get` |
| Rotate key | `POST /api/v1/kms/keys/{name}/rotate` | `RotateKey` | `quicbaas_kms_rotate_key` | `RotateKey` | `keys:create` |
| Delete key | `DELETE /api/v1/kms/keys/{name}` | `DeleteKey` | `quicbaas_kms_delete_key` | `DeleteKey` | `keys:delete` |
| Revoke key | `POST /api/v1/kms/keys/{name}/revoke` | `RevokeKey` | `quicbaas_kms_revoke_key` | `RevokeKey` | `keys:delete` |
| Export key | `POST /api/v1/kms/keys/{name}/export` | `ExportKey` | `quicbaas_kms_export_key` | `ExportKey` | `keys:create` |
| Unwrap key | `POST /api/v1/kms/keys/unwrap` | `UnwrapKey` | `quicbaas_kms_unwrap_key` | `UnwrapKey` | `keys:create` |
| List key versions | `GET /api/v1/kms/keys/{name}/versions` | `ListKeyVersions` | `quicbaas_kms_key_versions` | `ListKeyVersions` | `keys:get` |
| Update key status | `PUT /api/v1/kms/keys/{name}/status` | `UpdateKeyStatus` | `quicbaas_kms_key_status_update` | `UpdateKeyStatus` | `keys:create` |
| Get key metadata | `GET /api/v1/kms/keys/{name}/metadata` | `GetKeyMetadata` | `quicbaas_kms_get_metadata` | `GetKeyMetadata` | `keys:get` |
| Update key metadata | `PUT /api/v1/kms/keys/{name}/metadata` | `UpdateKeyMetadata` | `quicbaas_kms_update_metadata` | `UpdateKeyMetadata` | `keys:rotate` |
| Set key policy | `PUT /api/v1/kms/keys/{name}/policy` | `SetKeyPolicy` | `quicbaas_kms_set_policy` | `SetKeyPolicy` | `keys:create` |
| Get key policy | `GET /api/v1/kms/keys/{name}/policy` | `GetKeyPolicy` | `quicbaas_kms_get_policy` | `GetKeyPolicy` | `keys:get` |
| Set rotation policy | `PUT /api/v1/kms/keys/{name}/rotation-policy` | `SetKeyRotationPolicy` | `quicbaas_kms_set_rotation_policy` | `SetKeyRotationPolicy` | `keys:create` |
| Get rotation policy | `GET /api/v1/kms/keys/{name}/rotation-policy` | `GetKeyRotationPolicy` | `quicbaas_kms_get_rotation_policy` | `GetKeyRotationPolicy` | `keys:get` |
| Delete rotation policy | `DELETE /api/v1/kms/keys/{name}/rotation-policy` | `DeleteKeyRotationPolicy` | `quicbaas_kms_delete_rotation_policy` | `DeleteKeyRotationPolicy` | `keys:delete` |
| Supported algorithms | `GET /api/v1/kms/algorithms` | `GetSupportedAlgorithms` | `quicbaas_kms_get_supported_algorithms` | `GetSupportedAlgorithms` | `keys:list` |
| Backend status | `GET /api/v1/kms/backend/status` | `BackendStatus` | `quicbaas_kms_backend_status` | `BackendStatus` | `keys:get` |

The server also serves these routes. The `quicbaas` CLI calls them over REST;
the `kms.Client` type has no method for them.

| Capability | REST and QUIC | gRPC and Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|
| Set key safety | `PUT /api/v1/kms/keys/{name}/safety` | MISSING | `quicbaas_kms_set_key_safety` | `SetKeySafety` | `keys:create` |
| Clear key safety | `DELETE /api/v1/kms/keys/{name}/safety` | MISSING | `quicbaas_kms_clear_key_safety` | `ClearKeySafety` | `keys:delete` |
| Safety check | `GET /api/v1/kms/safety/check` | MISSING | `quicbaas_kms_safety_check` | `SafetyCheck` | `keys:get` |
| Safety report | `GET /api/v1/kms/safety/report` | MISSING | `quicbaas_kms_safety_report` | `SafetyReport` | `keys:get` |
| Backend test | `POST /api/v1/kms/backend/test` | MISSING | `quicbaas_kms_backend_test` | `BackendTest` | `keys:create` |
| Encrypt with a key | `POST /api/v1/kms/encrypt/{name}` | MISSING | `quicbaas_kms_encrypt` | MISSING | `keys:create` |
| Decrypt with a key | `POST /api/v1/kms/decrypt/{name}` | MISSING | `quicbaas_kms_decrypt` | MISSING | `keys:create` |

## `quicbaas.Crypto` — operations

SDK package `sdk/go/client/crypto`.

| Capability | REST and QUIC | gRPC and Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|
| Encrypt | `POST /api/v1/crypto/encrypt/{name}` | `Encrypt` | `quicbaas_crypto_encrypt` | `Encrypt` | `keys:create` |
| Decrypt | `POST /api/v1/crypto/decrypt/{name}` | `Decrypt` | `quicbaas_crypto_decrypt` | `Decrypt` | `keys:create` |
| Encrypt batch | `POST /api/v1/crypto/encrypt/{name}/batch` | MISSING | `quicbaas_crypto_encrypt_batch` | `EncryptBatch` | `keys:create` |
| Decrypt batch | `POST /api/v1/crypto/decrypt/{name}/batch` | MISSING | `quicbaas_crypto_decrypt_batch` | `DecryptBatch` | `keys:create` |
| Rewrap | `POST /api/v1/crypto/rewrap/{name}` | `Rewrap` | `quicbaas_crypto_rewrap` | `Rewrap` | `keys:create` |
| Sign | `POST /api/v1/crypto/sign/{name}` | `Sign` | `quicbaas_crypto_sign` | `Sign` | `keys:create` |
| Verify | `POST /api/v1/crypto/verify/{name}` | `Verify` | `quicbaas_crypto_verify` | `Verify` | `keys:create` |
| Generate data key | `POST /api/v1/crypto/datakey/{name}` | `GenerateDataKey` | MISSING | `GenerateDataKey` | `keys:create` |
| Generate wrapped data key | MISSING | MISSING | MISSING | `GenerateWrappedDataKey` | — |
| Generate HMAC | MISSING | `GenerateHMAC` | MISSING | `GenerateHMAC` | — |
| Verify HMAC | MISSING | `VerifyHMAC` | `quicbaas_crypto_verify_hmac` | `VerifyHMAC` | — |
| Generate random | `POST /api/v1/crypto/random` | `GenerateRandom` | MISSING | `GenerateRandom` | `keys:create` |
| Hash | `POST /api/v1/crypto/hash` | `Hash` | `quicbaas_crypto_hash` | `Hash` | `keys:create` |

The MCP rows marked `MISSING` exist on the server under another name:
`quicbaas_crypto_datakey`, `quicbaas_crypto_datakey_wrapped`,
`quicbaas_crypto_hmac` and `quicbaas_crypto_random`. The SDK calls a name the
server does not register, so the call fails. Call those tools by their server
name from an MCP client.

## Request and response schemas

Fields, algorithms and errors are go-xkms's:
[Key Management — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/api.md),
[Symmetric Encryption & AEAD — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/symmetric-aead/api.md),
[Signing — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/signing/api.md),
[Crypto Backends — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/crypto-backends/api.md).
QuicBaaS's request and reply messages are in `api/proto/kms.proto` and the
request types in `sdk/go/client/kms` and `sdk/go/client/crypto`. Data
encryption keys are in
[../data-encryption-keys/api.md](../data-encryption-keys/api.md).

### RSA-PSS signing

A sign request accepts:

- `padding` — `PKCS1V15` (the default) or `PSS`. RSA keys only.
- `pss_salt_length` — the salt in bytes. 0 means the hash length. -1 means
  the signer chooses, capped at the hash length in FIPS mode.
- `mgf1_hash` — empty, or equal to `hash_algorithm`.

The reply carries `padding` and `pss_salt_length`, the padding and salt the
server applied. A key manager that cannot sign with PSS refuses the request
as invalid input. A verify request has no padding field, so PSS signatures
cannot be verified through this API.

Path parameters URL-encode hierarchical key names
(`tenant-123%2Fprod%2Fdb-key`).
