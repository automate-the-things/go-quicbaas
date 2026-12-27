# SSH — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every operation on every transport, with its permission. Feature folder: `docs/ssh/`.

REST paths are under `/api/v1/ssh`. The same routes are served under
`/api/v1/xkms/v1/ssh` for the go-xkms REST client. The gRPC service is
`quicbaas.ssh.v1.SSHService`; the Unix socket serves the same service. MCP names
have the prefix `quicbaas_ssh_`. Embedded calls use the same SDK methods in the
process. QUIC is the REST route over HTTP/3, on the REST port (see
[multiprotocol-api](../multiprotocol-api/architecture.md#quic-sdk-client-only)).

| Capability | REST | gRPC method | MCP | SDK (`Security().SSH()`) | Permission |
|---|---|---|---|---|---|
| Generate a key | `POST /keys` | `GenerateSSHKey` | `key_generate` | `Keys().Generate` | `keys:create` |
| Import a key | `POST /keys/import` | `ImportSSHKey` | `key_import` | `Keys().Import` | `keys:import` |
| Read a key's metadata | `GET /keys/{scope}/{owner}/{name}` | `GetSSHKey` | `key_get` | `Keys().Get` | `keys:get` |
| List keys | `GET /keys` | `ListSSHKeys` | `key_list` | `Keys().List` | `keys:list` |
| Delete a key | `DELETE /keys/{scope}/{owner}/{name}` | `DeleteSSHKey` | `key_delete` | `Keys().Delete` | `keys:delete` |
| Export the public key | `GET /keys/{scope}/{owner}/{name}/public` | `ExportSSHPublicKey` | `key_export` | `Keys().ExportPublic` | `keys:get` |
| Sign a digest | `POST /keys/{scope}/{owner}/{name}/sign` | `SignSSHDigest` | `key_sign` | `Keys().Signer` | `keys:sign` |
| Pin a host key | `POST /known-hosts` | `AddSSHKnownHost` | `known_host_add` | `KnownHosts().Add` | `keys:create` |
| List pins | `GET /known-hosts` | `ListSSHKnownHosts` | `known_host_list` | `KnownHosts().List` | `keys:list` |
| Remove a pin | `DELETE /known-hosts/{host}` | `RemoveSSHKnownHost` | `known_host_remove` | `KnownHosts().Remove` | `keys:delete` |
| Check a host key | `POST /known-hosts/{host}/verify` | `MISSING` | `MISSING` | `KnownHosts().Verify` (from the list) | `keys:verify` |
| Add an authorized key | `POST /authorized/keys` | `AddSSHAuthorizedKey` | `authorized_add` | `AuthorizedKeys().Add` | `keys:create` |
| Read an authorized key | `GET /authorized/keys/{scope}/{owner}/{name}` | `MISSING` | `MISSING` | `AuthorizedKeys().Get` (from the list) | `keys:get` |
| List authorized keys | `GET /authorized/keys` | `ListSSHAuthorizedKeys` | `authorized_list` | `AuthorizedKeys().List` | `keys:list` |
| Remove an authorized key | `DELETE /authorized/keys/{scope}/{owner}/{name}` | `RemoveSSHAuthorizedKey` | `authorized_remove` | `AuthorizedKeys().Remove` | `keys:delete` |
| Check an authorized key | `POST /authorized/verify` | `MISSING` | `MISSING` | `AuthorizedKeys().Verify` (from the list) | `keys:verify` |
| Format an `authorized_keys` line | `POST /authorized` | `EmitSSHAuthorizedKey` | `authorized_emit` | `AuthorizedKeys().Emit` | `keys:get` |

The SDK's checks and `AuthorizedKeys().Get` run in the client from a list, so
over the SDK they need `keys:list`.

## REST Request Bodies

| Endpoint | Fields |
|---|---|
| `POST /keys` | `scope`, `owner`, `name`, `algorithm`, `rsa_bits`, `comment` |
| `POST /keys/import` | `scope`, `owner`, `name`, `comment`, `pem` (base64), `passphrase_b64` |
| `POST .../sign` | `digest` (base64), `algorithm` |
| `POST /known-hosts/{host}/verify`, `POST /authorized/verify` | `scope`, `owner`, `fingerprint`, `algorithm` |

Lists reply `{"items": [...]}` and take `scope` and `owner` in the query. A
create replies `201`; a delete replies `204`.

## Errors

| Status | Condition |
|---|---|
| 400 | Invalid request, or an algorithm that does not fit the key |
| 404 | No such key, pin or entry |
| 409 | The host key differs from the pin; the body has `expected` and `received` |
| 503 | The server has no SSH key store |
