# SSH — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: exported surface, invariants, errors, configuration. Feature folder: `docs/ssh/`.

## SSH — SSHService

`Security().SSH()` is the one SDK entry point for SSH keys, known hosts and
authorized keys. `SSHService` is an alias of the go-xkms client contract, so a
consumer does not import go-xkms.

```go
ssh := client.Security().SSH()

key, err := ssh.Keys().Generate(ctx, sshclient.GenerateRequest{
    Scope: "user", Owner: "alice", Name: "laptop", Algorithm: "ed25519",
})

// Signer fetches the public key once, then sends digests to the server.
signer, err := ssh.Keys().Signer(ctx, sshclient.GetKeyRequest{
    Scope: "user", Owner: "alice", Name: "laptop",
})

err = ssh.AuthorizedKeys().Add(ctx, sshclient.AddAuthorizedKeyRequest{
    Scope: "user", Owner: "alice", Name: "deploy", Line: key.PublicKey,
})
```

| Sub-client | Methods |
|------------|-------|
| `Keys()` | `Generate`, `Import`, `Get`, `List`, `Delete`, `ExportPublic`, `Signer` |
| `KnownHosts()` | `Add`, `List`, `Remove`, `Verify`, `Callback` |
| `AuthorizedKeys()` | `Add`, `Get`, `List`, `Remove`, `Emit`, `Verify` |
| `Session()` | `Dial` |

`KnownHosts().Verify` and `Callback`, and `AuthorizedKeys().Get` and `Verify`,
are decided in the client from a list. `Close()` does nothing: the transport
belongs to the SDK client. `Console` returns `CodeUnimplemented` on every
transport.

The package `sdk/go/client/ssh` holds the client and the wire types. The embedded,
REST, gRPC and MCP transports each have a handler for `quicbaas.SSH`; QUIC uses
the REST one and Unix the gRPC one. The service is
`pkg/service/ssh_service.go`; its permissions are in [api.md](api.md).

## Session().Dial

`Dial` connects from the caller's process. It uses the server for two things:
`Keys().Signer` signs, and `KnownHosts().Callback` checks the host key against
the pins of `HostKeyScope` and `HostKeyOwner` (default: the key's scope and
owner).

- An unpinned host fails with `CodeNotFound` and a changed key with
  `*HostKeyMismatchError`, inside the handshake error; use `errors.As`. The key
  signs nothing for a host that failed.
- Cancelling the context stops `Dial` at any stage. After `Dial` returns, the
  session has its own context.

## Signature Algorithms

An RSA key signs with `rsa-sha2-256` or `rsa-sha2-512` when the SSH server asks
for it. The sign request carries the algorithm. An algorithm that does not fit
the key, or that the key store cannot use, is refused as an invalid request; the
service never replaces a named algorithm with SHA-1. A sign request for an RSA
key that names no algorithm, or names `ssh-rsa`, gets the key's default
signature, `ssh-rsa` with SHA-1. Name an `rsa-sha2` algorithm to avoid it.

## Configuration

| Key | Default | Meaning |
|---|---|---|
| `xkms.url` | empty | Remote go-xkms server that holds the SSH keys. Empty uses the sealed local store |
| `xkms.token` | empty | Bearer token for that server |

## Errors

| Error | Condition |
|---|---|
| `SSHNotConfiguredError` | The server has no SSH key store |
| `SSHMissingDigestError` | A sign request without a digest |
| `SSHPassphraseDecodeError` | The passphrase is not valid base64 |
| `SSHStoreMigrationError` | The old plaintext store could not be moved; the server does not start |
| `SSHStoreBuildError` | The key store client could not be built; the server does not start |

## Other SDK Security Services

`Security()` also gives access to these services. Each is documented in its own
feature folder.

| Accessor | Documentation |
|---|---|
| `KMS()`, `Crypto()` | [kms](../kms/) |
| `Secrets()`, `DynamicSecrets()` | [secrets](../secrets/) |
| `Certificate()`, `CertificateExt()`, `ACME()` | [certificate-authority](../certificate-authority/) |
| `Barrier()`, `SealStore()` | [barrier](../barrier/) |
| `Ceremony()`, `Trust()` | [bootstrap](../bootstrap/) |
| `Credentials()` | [credentials](../credentials/) |
| `DEK()`, `TenantDEK()` | [data-encryption-keys](../data-encryption-keys/) |
| `RBAC()` | [authorization](../authorization/) |
| `Attestation()`, `TPMPolicy()` | [attestation](../attestation/) |
| `QRDBAudit()` | [audit-logging](../audit-logging/) |

`Barrier()`, `Ceremony()`, `Credentials()`, `SealStore()`, `TenantDEK()` and
`QRDBAudit()` also return an error. An embedded client built with `WithEmbedded`
needs `WithEmbeddedQRDB` for them.

### Auth — AuthService

`Security().Auth()` holds login and sessions, and these sub-services:

| Accessor | Purpose |
|---|---|
| `BeginLogin`, `FinishLogin` | Login with a certificate, a passkey or a PIV card |
| `Factors()`, `AdminFactors()` | Enrolling and removing a user's authentication factors |
| `FIDO2()` | Passkey ceremonies |
| `PIV()` | PIV slots on the server's crypto backends |
| `Devices()` | FIDO2 devices attached to this computer; makes no request |
| `UserByCertificate`, `UserByCertThumbprint` | The user that a client certificate belongs to |

See [identity-provider](../identity-provider/) and [iam](../iam/).
