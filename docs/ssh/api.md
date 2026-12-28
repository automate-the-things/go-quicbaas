# SSH — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every operation on every transport, with its permission. Feature folder: `docs/ssh/`.

REST paths are under `/api/v1/ssh`. The same routes are served under
`/api/v1/xkms/v1/ssh` for the go-xkms REST client. The gRPC service is
`quicbaas.ssh.v1.SSHService`; the Unix socket serves the same service. MCP
tools are derived from the gRPC methods; their names have the prefix
`quicbaas_ssh_v1_SSHService_`. Embedded calls use the same SDK methods in the
process. QUIC is the REST route over HTTP/3, on the REST port of a server with TLS (see
[multiprotocol-api](../multiprotocol-api/architecture.md#quic-sdk-client-only)).

| Capability | REST | gRPC method | MCP | SDK (`Security().SSH()`) | Permission |
|---|---|---|---|---|---|
| Generate a key | `POST /keys` | `GenerateSSHKey` | `GenerateSSHKey` | `Keys().Generate` | `keys:create` |
| Import a key | `POST /keys/import` | `ImportSSHKey` | `ImportSSHKey` | `Keys().Import` | `keys:import` |
| Read a key's metadata | `GET /keys/{scope}/{owner}/{name}` | `GetSSHKey` | `GetSSHKey` | `Keys().Get` | `keys:get` |
| List keys | `GET /keys` | `ListSSHKeys` | `ListSSHKeys` | `Keys().List` | `keys:list` |
| Delete a key | `DELETE /keys/{scope}/{owner}/{name}` | `DeleteSSHKey` | `DeleteSSHKey` | `Keys().Delete` | `keys:delete` |
| Export the public key | `GET /keys/{scope}/{owner}/{name}/public` | `ExportSSHPublicKey` | `ExportSSHPublicKey` | `Keys().ExportPublic` | `keys:get` |
| Sign a digest | `POST /keys/{scope}/{owner}/{name}/sign` | `SignSSHDigest` | `SignSSHDigest` | `Keys().Signer` | `keys:sign` |
| Pin a host key | `POST /known-hosts` | `AddSSHKnownHost` | `AddSSHKnownHost` | `KnownHosts().Add` | `keys:create` |
| List pins | `GET /known-hosts` | `ListSSHKnownHosts` | `ListSSHKnownHosts` | `KnownHosts().List` | `keys:list` |
| Remove a pin | `DELETE /known-hosts/{host}` | `RemoveSSHKnownHost` | `RemoveSSHKnownHost` | `KnownHosts().Remove` | `keys:delete` |
| Check a host key | `POST /known-hosts/{host}/verify` | `MISSING` | `MISSING` | `KnownHosts().Verify` (from the list) | `keys:verify` |
| Add an authorized key | `POST /authorized/keys` | `AddSSHAuthorizedKey` | `AddSSHAuthorizedKey` | `AuthorizedKeys().Add` | `keys:create` |
| Read an authorized key | `GET /authorized/keys/{scope}/{owner}/{name}` | `MISSING` | `MISSING` | `AuthorizedKeys().Get` (from the list) | `keys:get` |
| List authorized keys | `GET /authorized/keys` | `ListSSHAuthorizedKeys` | `ListSSHAuthorizedKeys` | `AuthorizedKeys().List` | `keys:list` |
| Remove an authorized key | `DELETE /authorized/keys/{scope}/{owner}/{name}` | `RemoveSSHAuthorizedKey` | `RemoveSSHAuthorizedKey` | `AuthorizedKeys().Remove` | `keys:delete` |
| Check an authorized key | `POST /authorized/verify` | `MISSING` | `MISSING` | `AuthorizedKeys().Verify` (from the list) | `keys:verify` |
| Format an `authorized_keys` line | `POST /authorized` | `EmitSSHAuthorizedKey` | `EmitSSHAuthorizedKey` | `AuthorizedKeys().Emit` | `keys:get` |

The SDK's checks and `AuthorizedKeys().Get` run in the client from a list, so
over the SDK they need `keys:list`.

## REST Requests and Replies

| Endpoint | Fields |
|---|---|
| `POST /keys` | `scope`, `owner`, `name`, `algorithm`, `rsa_bits`, `comment`. There is no `backend` field here; gRPC, MCP and embedded calls have it |
| `POST /keys/import` | `scope`, `owner`, `name`, `comment`, `pem` (base64), `passphrase_b64` |
| `POST .../sign` | `digest` (base64), `algorithm` |
| `POST /known-hosts` | `scope`, `owner`, `host`, `public_key` (required), `source`. The fingerprint and algorithm come from the key |
| `POST /authorized/keys` | `scope`, `owner`, `name`, `line`, `options`, `comment` |
| `POST /authorized` | `public_key`, `options`, `comment` |
| `POST /known-hosts/{host}/verify`, `POST /authorized/verify` | `scope`, `owner`, `fingerprint`. An `algorithm` is accepted and not compared |

Lists reply `{"items": [...]}` and take `scope` and `owner` in the query, as
`DELETE /known-hosts/{host}` does. A create replies `201` and a delete `204`. The
host-key check replies `204` when the key matches; the authorized-key check
replies `200` with the entry.

## Errors

| Status | Condition |
|---|---|
| 400 | Invalid request, or an algorithm that does not fit the key |
| 404 | No such key, pin or entry |
| 409 | The host key differs from the pin; the body has `expected` and `received` |
| 409 | The pin or entry exists already, or another owner has a `tenant` key of that name |
| 500 | Any other failure |
| 503 | The server has no SSH key store |

gRPC replies `Unavailable` when there is no key store, and `InvalidArgument` for
a missing digest, an undecodable passphrase or an algorithm that does not fit.
For a missing or duplicate item it replies `NotFound` or `AlreadyExists` when the
keys are on a remote go-xkms server (`xkms.url`), and `Internal` when they are in
the local store.
