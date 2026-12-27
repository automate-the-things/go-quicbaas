# SSH — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design and boundaries of the server-held SSH keys. Feature folder: `docs/ssh/`.

## Purpose

Agent deployment and git over SSH need SSH keys. This feature keeps the private
half in the server. A caller asks for a key to be generated and later for a
digest to be signed. It never holds the key.

## Shape

The service (`quicbaas.SSH`) has 14 methods:

| Group | Methods |
|---|---|
| Keys | `GenerateKey`, `ImportKey`, `GetKey`, `ListKeys`, `DeleteKey`, `ExportPublicKey`, `SignDigest` |
| Known hosts | `AddKnownHost`, `ListKnownHosts`, `RemoveKnownHost` |
| Authorized keys | `AddAuthorizedKey`, `ListAuthorizedKeys`, `RemoveAuthorizedKey`, `EmitAuthorizedKey` |

No method exports a private key. Every item is addressed by scope (`user`,
`tenant` or `service`), owner and name.

## Component Boundaries

- **go-xkms** owns the key store, the crypto and the client contract. See its
  [SSH keys documentation](https://github.com/jeremyhahn/go-xkms/blob/main/docs/ssh-keys/architecture.md).
- **This project** composes the go-xkms client in the server
  (`pkg/server/ssh_store.go`) and offers it on its own transports
  (`pkg/service/ssh_service.go`). This facade is a parallel implementation that
  the [SPEC](../SPEC.md) row `ssh` removes.
- **[Software factory](../software-factory/)** uses the keys:
  `quicbaas fleet deploy --ssh-key-name` names a key held here. So do a
  project's git access key and its commit signing key.

## Where the Keys Live

- **Storage** is the platform shard of the embedded go-qrdb node, under
  `__sys:ssh/`. It is replicated, and the barrier encrypts it at rest. Tenant
  data operations cannot reach it. No private key is written to a file.
- **Backend keys**: a key generated with a `Backend` is created and used on that
  registered crypto backend. A hardware-backed private key does not leave the
  device. The CLI has no flag for it. gRPC, MCP and embedded requests carry the
  field; REST and QUIC drop it, and the key is then a software key.
- **`xkms.url`**, when set, replaces the local store with a remote go-xkms
  server. `xkms.token` is the bearer token for it. The remote connection serves
  SSH only.

**Fail closed.** A server with its seal disabled and no `xkms.url` has no SSH
key store. Every call then fails with `SSHNotConfiguredError` (status 503).
There is no file-backed fallback.

### Migration from the plaintext store

A sealed server without `xkms.url` that finds a store in `<data-dir>/xkms-ssh`
moves it at start:

1. It copies each record into the sealed store and reads it back.
2. It proves each key: the public key and fingerprint must match, and a
   signature made with the sealed key must verify against the old public key.
3. It renames the directory to `xkms-ssh.wiping`, overwrites and removes each
   file. A start after an interrupted wipe finishes the wipe.

A failure stops the start with `SSHStoreMigrationError` and leaves the old store
as it was. A record that the sealed store already holds with other bytes is a
`RecordConflictError`; nothing is overwritten. A server that is not sealed warns
and leaves the old store in place. With `xkms.url` set, the old store is neither
read nor moved.

Overwriting destroys the live copy only. Snapshots, backups and some file
systems and disks can keep old blocks, so replace every migrated key.

## Signing

```
operator ── fleet deploy --ssh-key-name ──▶ SSH handshake with the target host
   │                                             │ needs a signature
   └── SignDigest(digest) ──▶ server ── signature ──▶ handshake continues
```

For `fleet deploy` and `Session().Dial`, the SSH connection runs from the
caller's process to the target host. The server receives a digest, signs it and
returns the signature. The SSH stream does not pass through the server, so it is
not a jump host.

A project's git work runs in the server, which opens that SSH connection itself.
It does not use the known hosts of this feature: it pins a git host's key at the
first contact, in `.hostkeys` under the projects root, and checks it afterwards.

Each `SignDigest` call that reaches the key store is written to the audit log as
`ssh.key.sign`, with the caller's name and whether it succeeded. The record is
best effort: a signature does not fail when the audit log is unavailable. A call
refused for a missing permission or a missing digest has no such record, and
neither has a signature the server makes for its own git work.

## Trust Boundaries

- **`SignDigest` is a signing service.** Whoever may call it can authenticate as
  the key without holding it. The permission `keys:sign` is the control: grant it
  as carefully as you would hand out the key.
- **Known hosts decide which host is trusted.** Whoever can add a pin can make a
  substituted host look right.

## What This Feature Does Not Do

- No interactive console and no port forwarding.
- No agent forwarding. `quicbaas ssh agent` serves one stored key on a local
  agent socket; it does not forward an existing agent.
- No automatic rotation. Generate a new key, distribute it, delete the old one.
- No delivery of public keys to hosts. `EmitAuthorizedKey` only formats the line.
