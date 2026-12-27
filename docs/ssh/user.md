# SSH — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Working with server-held SSH keys, known hosts and authorized keys. Feature folder: `docs/ssh/`.

The private key stays in the server. You take the public half, and the server
signs when something needs to log in with the key.

## Before You Start

- The server must be initialized and unsealed. A server with its seal disabled
  has no SSH key store.
- You need a permission for each kind of work, for example `keys:create` to
  generate and `keys:sign` to use a key. [api.md](api.md) has the list.

## Deploy with a Server-Held Key

```bash
# 1. Generate the key. The command prints the public key.
quicbaas ssh keys generate --name fleet-deploy

# 2. Print the public key again when you need it.
quicbaas ssh keys export --name fleet-deploy

# 3. Add that line to ~/.ssh/authorized_keys on the target host.

# 4. Pin the target's host key.
quicbaas ssh known-hosts add --host target-host.example.com --file host_key.pub

# 5. Deploy by key name.
quicbaas fleet deploy \
  --ssh user@target-host.example.com \
  --ssh-key-name fleet-deploy \
  --server https://quicbaas.example.com
```

You do step 3 yourself: the server has no way onto a host that does not trust it
yet.

## Look at Keys

```bash
quicbaas ssh keys list
quicbaas ssh keys get --name fleet-deploy
```

## Import a Key You Already Have

```bash
quicbaas ssh keys import --name old-deploy --from-file ~/.ssh/id_ed25519
```

The command always asks for a passphrase and refuses an empty one. When the key
has none, type any text; it is not used. The command does not delete the file. Delete
it yourself, or the key can still leak from there.

## Retire a Key

```bash
quicbaas ssh keys delete --name fleet-deploy
```

Then remove the public key from `authorized_keys` on each host.

## Known Hosts and Authorized Keys

```bash
quicbaas ssh known-hosts list
quicbaas ssh known-hosts remove --host target-host.example.com

quicbaas ssh authorized add "$(quicbaas ssh keys export --name fleet-deploy)" --name fleet-deploy
quicbaas ssh authorized list
quicbaas ssh authorized remove --name fleet-deploy
```

Give write access to known hosts only to people you trust: a wrong pin makes a
false host look right.

## Sign Git Commits with a Server-Held Key

`quicbaas ssh agent` serves a stored key to `git` and `ssh`. See
[cli.md](cli.md#quicbaas-ssh-agent).

## Troubleshooting

| Symptom | Cause |
|---|---|
| No command exports the private key | There is none. Use `keys export` for the public half |
| Status 503, `ssh client is not configured on this server` (gRPC: `ssh is not configured on this server`) | The server has its seal disabled and has no `xkms.url` |
| Deploy fails in the SSH handshake | The public key is not in the target's `authorized_keys`, or it is there for another user |
| Deploy refuses the host key | The host is not pinned, or it is pinned under another scope or owner |
| `generate` is refused but `list` works | The permission `keys:create` is missing |
