# SSH — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag. Feature folder: `docs/ssh/`.

The commands use the same global `--server`, `--transport` and `--tls-*` flags
as every other `quicbaas` command. The server they reach must hold the key
store: a temporary in-process server (`--transport embedded` from the CLI) has
none.

## Commands

| Command | Description |
|---------|-------------|
| `ssh keys generate` | Create a key and print its public half |
| `ssh keys import` | Import a PEM private key |
| `ssh keys list` (`ls`) | List keys |
| `ssh keys get` | Show a key's metadata |
| `ssh keys delete` (`rm`, `remove`) | Remove a key |
| `ssh keys export` | Print the public key as an `authorized_keys` line |
| `ssh known-hosts add` | Pin a host's public key |
| `ssh known-hosts list` (`ls`) | List pins |
| `ssh known-hosts remove` (`rm`, `delete`) | Remove a pin |
| `ssh authorized add <line>` | Store an `authorized_keys` line under a name |
| `ssh authorized list` (`ls`) | Print the stored lines |
| `ssh authorized remove` (`rm`, `delete`) | Remove a stored line |
| `ssh agent` | Serve a stored key on a local ssh-agent socket |

`known-hosts` is also `host-keys`, and `authorized` is also `authorized-keys`.

## Scope, Owner and Name

| Flag | Description |
|------|-------------|
| `--scope` | `user`, `tenant` or `service`. Default `user` |
| `--owner` | Owner. Default `$USER`, then `$LOGNAME`, then `default`, for every scope |
| `--name` | Name of the key or entry. Required, except for the list commands and `keys import`. `known-hosts` has no `--name`: it takes `--host` |

`keys list` has no defaults: without `--scope` and `--owner` it sends no filter.

`fleet deploy` uses the same owner default when `--ssh-key-owner` is not given,
for every scope. A key created with `--owner` therefore needs the same value in
`--ssh-key-owner`.

## quicbaas ssh keys generate

| Flag | Description |
|------|-------------|
| `--type` | `ed25519` (default), `rsa`, `ecdsa-p256`, `ecdsa-p384` or `ecdsa-p521` |
| `--bits` | RSA key size; 4096 when not given |
| `--comment` | Comment in the public key |

```bash
quicbaas ssh keys generate --name fleet-deploy --type ed25519
```

## quicbaas ssh keys import

| Flag | Description |
|------|-------------|
| `--from-file` | PEM file. Required |
| `--comment` | Comment in the public key |

Without `--name` the key gets the file's name without its extension. The command
always asks for a passphrase on a terminal, or reads one line from stdin, and
refuses an empty one. For a key without a passphrase give any text; it is not
used. The file is not deleted.

```bash
quicbaas ssh keys import --from-file ~/.ssh/id_ed25519 --name laptop-key
```

## quicbaas ssh keys export

```bash
quicbaas ssh keys export --name fleet-deploy
```

## quicbaas ssh known-hosts add

| Flag | Description |
|------|-------------|
| `--host` | Host. Required |
| `--key` | Host key as an `authorized_keys` line |
| `--file` | Read the host key from this file; used when `--key` is not given |
| `--source` | Where the key came from, for example `manual` |

`known-hosts remove` takes `--host`.

```bash
quicbaas ssh known-hosts add --host node-a.example.com --file node-a.pub
```

`fleet deploy` looks for the pin under the same scope and owner as the key it
uses.

## quicbaas ssh authorized

```bash
quicbaas ssh authorized add "$(quicbaas ssh keys export --name fleet-deploy)" --name fleet-deploy
quicbaas ssh authorized list
quicbaas ssh authorized remove --name fleet-deploy
```

## quicbaas ssh agent

Serves one stored key to `git` and `ssh`. The agent holds the public half and the
server makes each signature. It prints `SSH_AUTH_SOCK=<path>` when it listens,
runs until it is interrupted, and removes the socket.

| Flag | Description |
|------|-------------|
| `--socket-dir` | Directory for the socket. It must not exist yet. Default: a private temporary directory |
| `--env-file` | Also write `SSH_AUTH_SOCK=<path>` to this file, with mode 0600 |

```bash
quicbaas ssh agent --scope service --owner release --name release-signing \
  --env-file "$HOME/.quicbaas-agent.env" &

# When the file exists:
. "$HOME/.quicbaas-agent.env"; export SSH_AUTH_SOCK
PUB=$(quicbaas ssh keys export --scope service --owner release --name release-signing)
git -c gpg.format=ssh -c user.signingkey="key::$PUB" commit -S -m "message"
git push
```

## See Also

- [Fleet quick start](../agent-fleet/user.md#quick-start)
- [`fleet deploy`](../agent-fleet/cli.md#fleet-deploy)
