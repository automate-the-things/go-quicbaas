<!--
Copyright (c) 2025 Jeremy Hahn
Copyright (c) 2025 Automate The Things, LLC
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Barrier — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/barrier/`.

`quicbaas barrier` operates the **system** barrier. A tenant's own barrier has
its own group, `quicbaas iam tenant barrier`; see
[multi-tenancy/cli.md](../multi-tenancy/cli.md). The code is
[`cmd/quicbaas/barrier.go`](../../cmd/quicbaas/barrier.go).

## Flags on every verb

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--output` | string | `table` | `table`, `json` or `yaml`. For `yaml`, `status` and `recovery generate` print plain text, and `enable-encryption` prints the table |
| `--transport` | string | `unix` | `unix`, `grpc`, `rest`, `mcp`, `quic` or `embedded` |
| `--address` | string | per transport | Server address |
| `--timeout` | duration | `30s` | Also bounds the wait for a passphrase on standard input |

### Transport parity is guaranteed, not conditional

Every verb goes through the SDK's `Security().Barrier()` client, so a verb and
its flags are the same on each transport the server answers. The server answers
REST, gRPC, MCP and Unix. `--transport quic` is REST over HTTP/3 on the REST
port and needs TLS; it does not reach a node that started sealed and is not yet
unsealed. The rule for all features is in
[multiprotocol-api/architecture.md](../multiprotocol-api/architecture.md); the
barrier matrix is in [api.md](api.md).

## Secret input

A value typed on the command line is visible in the process list and stays in
the shell history. Use standard input or a file.

### Passphrase

The first source that is present wins:

| Order | Source | Notes |
|---|---|---|
| 1 | `--passphrase-stdin` | One line, at most 4096 bytes. Refused where a read cannot be bounded by `--timeout` (Windows) |
| 2 | `QUICBAAS_BARRIER_PASSPHRASE` | Readable by processes of the same user |
| 3 | `--passphrase` | Visible in the process list |

The passphrase protects the barrier key. It is not a PIN.

### PINs

The Security Officer (SO) PIN and the user PIN authorise administration.

| Order | SO PIN | User PIN |
|---|---|---|
| 1 | `--so-pin-file <path>` (`-` is standard input) | `--user-pin-file <path>` |
| 2 | `QUICBAAS_SO_PIN`, then `QUICBAAS_BARRIER_SO_PIN` | `QUICBAAS_USER_PIN` |

No barrier verb takes a PIN on the command line: `--so-pin` and `--user-pin` are
refused as unknown flags ([#226](https://github.com/jeremyhahn/go-quicbaas/issues/226)).
An empty path or an empty file is refused. A PIN and a passphrase cannot both
come from standard input. `barrier seal` reads its SO PIN differently; see
[seal](#seal).

### Shares

No verb takes the shares of a Shamir barrier. Each holder submits their own share
with `POST /v1/barrier/quorum/begin` and `POST /v1/barrier/quorum/submit`; see
[Holder quorum](api.md#holder-quorum). The same two calls rekey the barrier, use
the recovery keys and issue a root token.

## Verbs

### status

```bash
quicbaas barrier status
quicbaas barrier status --output json
```

The table shows the state, the strategy, whether it is hardware-backed, and the
time of initialisation. A sealed barrier answers only that it is sealed and
initialised.

### init

| Flag | Default | Meaning |
|---|---|---|
| `--barrier-strategy` | `passphrase` | `none`, `passphrase` or `shamir` |
| passphrase flags | | Required unless the strategy is `none`; refused with `none` |
| SO PIN and user PIN flags | | Give both or neither. Refused with `none` (`PINsNotAllowedError`) |

A node refuses `barrier init` on its own barrier. `quicbaasd init` initialises
it, on the data directory of the stopped node. For a node that `quicbaasd node`
or `quicbaasd cluster` runs, set `server.mode: cluster` in the configuration
file, so that init uses the same mode; the node must be the one member of its
cluster. The node then starts sealed:

```bash
# The PINs come from QUICBAAS_SO_PIN and QUICBAAS_USER_PIN.
quicbaasd init --config /etc/quicbaas/config.yaml \
  --barrier-strategy passphrase --passphrase "$PP"

# After the node is started:
printf '%s' "$PP" | quicbaas barrier unseal --passphrase-stdin
```

The barrier takes the strategy the server is configured with, whatever
`--barrier-strategy` names. Only a call that carries the strategy to QuicBaaS's
own handler is refused when the two differ: `mcp`, and `rest` on a node that
started sealed. `unix` and `grpc` do not send it. On an initialised barrier,
`init` without PINs changes nothing and succeeds. `none` stores data in clear
text. `shamir` here takes one passphrase and seals no share to an officer.

The split between officers is chosen on the server host, before the first start,
with `quicbaasd init --barrier-strategy shamir --shares 5 --threshold 3`; see
[the Shamir flow](../bootstrap/cli.md#shamir-the-ceremony-flow). The `barrier init-shamir`
verb was removed (#1830).

### unseal

Takes the passphrase flags only.

```bash
quicbaas barrier unseal --passphrase-stdin < /run/secrets/passphrase
```

### seal

| Flag | Default | Meaning |
|---|---|---|
| `--so-pin-stdin` | `false` | Read the SO PIN from standard input. Add `--assume-yes` |
| `-y`, `--assume-yes` | `false` | Do not ask for confirmation |

```bash
quicbaas barrier seal --so-pin-stdin --assume-yes < /run/secrets/so-pin
```

The PIN order is `--so-pin-stdin`, `QUICBAAS_SO_PIN`, `QUICBAAS_BARRIER_SO_PIN`. The
server needs the PIN when an SO PIN is set on it. There is no `--so-pin-file`
here.

### recovery generate

| Flag | Default | Meaning |
|---|---|---|
| `--threshold` | `0` | Recovery shares needed |
| `--so-pin-file` | | SO PIN file, `-` for standard input, or `QUICBAAS_SO_PIN`. Required when an SO PIN is set on the server |

```bash
quicbaas barrier recovery generate --threshold 3 --so-pin-file /run/secrets/so-pin
```

The server makes one share for each enrolled recovery holder and seals it to that
holder. No key is printed.

There is no verb for the recovery status or for deleting recovery keys; use the
API ([api.md](api.md)).

### enable-encryption

Moves an unencrypted (`none`) barrier to a keyed strategy.

| Flag | Default | Meaning |
|---|---|---|
| `--strategy` | | Required: `passphrase`, `shamir`, `pkcs11`, `tpm2`, `awskms`, `gcpkms`, `azurekv` or `vault` |
| `--tenant` | | Tenant whose barrier to migrate; empty is the system barrier |
| `--mechanism` | server: `swap` | `swap` or `in-place` |
| `--availability` | server: `online` | `online` keeps taking writes, `quiesced` blocks them |
| passphrase flags | | For a passphrase target |
| `--threshold`, `--total` | `0` | For a Shamir target: at least 2, and at least the threshold |

```bash
quicbaas barrier enable-encryption --strategy passphrase --passphrase-stdin < /run/secrets/passphrase
quicbaas barrier enable-encryption --tenant acme --strategy passphrase --passphrase-stdin < /run/secrets/passphrase
```

If the server answers for another scope than the one asked for, the verb fails
with `BarrierScopeMismatchError`.

The target is named `strategy` or `target_strategy` on the wire, depending on
the surface; see [the API page](api.md#enable-encryption-two-rest-shapes).

## Ceremony verbs

The Security Officer ceremony is not in this group. Its verbs are:

| Verb | Flags |
|---|---|
| `quicbaas init initialize` | `--server`, `--so-pin`/`--so-pin-file` and `--user-pin`/`--user-pin-file` (both PINs required), `--threshold` (below 2 is one administrator), `--so <name>:<csr path>` (repeatable, at least the threshold), `--hostname`, `--sans`, `--credential-seal-strategy` (`manual` or `barrier`) |
| `quicbaas init status` | `--server` |
| `quicbaas init officer register` | `--server`, `--username`, `--csr`, `--output` (file) |
| `quicbaas init officer list` | `--server` |
| `quicbaas init sign-csr` | `--username`, `--so-pin`/`--so-pin-file`, `--csr`, `--role`; all required. The certificate goes to standard output |

`quicbaas ceremony` has `status` and `sign-csr` with the same flags. The order of the ceremony is in
[bootstrap/cli.md](../bootstrap/cli.md).
