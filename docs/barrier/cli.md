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
| `--output` | string | `table` | `table`, `json` or `yaml`. For `yaml`, `status`, `rekey`, `recovery generate` and `recovery status` print plain text, and `root-token` and `enable-encryption` print the table |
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

### Shares and recovery keys

`unseal-shares`, `root-token` and `recovery recover` need exactly one of:

| Flag | Meaning |
|---|---|
| `--share <s>` | Repeat once per share |
| `--shares-file <path>` | File with the shares; `-` is standard input |

Neither or both gives `BarrierShareInputError`; an unreadable file gives
`BarrierSharesFileError`; an empty one gives `BarrierSharesFileEmptyError`.

## Verbs

### status

```bash
quicbaas barrier status
quicbaas barrier status --output json
```

The table shows the state, the strategy, whether it is hardware-backed, and the
time of initialisation.

### init

| Flag | Default | Meaning |
|---|---|---|
| `--barrier-strategy` | `passphrase` | `none`, `passphrase` or `shamir` |
| passphrase flags | | Required unless the strategy is `none`; refused with `none` |
| SO PIN and user PIN flags | | Give both or neither. Refused with `none` (`PINsNotAllowedError`) |

```bash
quicbaas barrier init --passphrase-stdin < /run/secrets/passphrase
quicbaas barrier init --passphrase-stdin \
  --so-pin-file /run/secrets/so-pin --user-pin-file /run/secrets/user-pin < /run/secrets/passphrase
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

### unseal-shares

```bash
quicbaas barrier unseal-shares --shares-file /run/secrets/shares
cat /run/secrets/shares | quicbaas barrier unseal-shares --shares-file -
```

The whole quorum goes in one call.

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

### rekey

| Flag | Default | Meaning |
|---|---|---|
| `--threshold` | `0` | New threshold, at least 2 |
| `--total` | `0` | New share count, at least the threshold |
| SO PIN flags | | Required when an SO PIN is set on the server |

```bash
quicbaas barrier rekey --threshold 3 --total 5 --so-pin-file /run/secrets/so-pin
```

The server refuses a rekey without both numbers; repeat the present ones to keep
the layout. The new shares are sealed to the officers and the old ones stop
working.

### recovery generate

Same flags and rules as `rekey`.

```bash
quicbaas barrier recovery generate --threshold 2 --total 3 --so-pin-file /run/secrets/so-pin
```

The recovery keys are sealed to the enrolled recovery officers and are not
printed.

### recovery recover

```bash
quicbaas barrier recovery recover --shares-file /run/secrets/recovery-keys
```

### recovery status

```bash
quicbaas barrier recovery status
quicbaas barrier recovery status --output json    # {"has_recovery_keys": true}
```

It says whether recovery keys exist and returns no key material. The barrier
must be unsealed.

### recovery delete

| Flag | Default | Meaning |
|---|---|---|
| `-y`, `--assume-yes` | `false` | Do not ask for confirmation |

```bash
quicbaas barrier recovery delete
```

The keys the recovery officers hold can then no longer recover the barrier. The
barrier must be unsealed.

### root-token

```bash
quicbaas barrier root-token --shares-file /run/secrets/shares
```

The token is shown once.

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
| `quicbaas init officer register` | `--server`, `--username`, `--csr`, `--output` (file), `--auth-factor`, `--auth-ref` |
| `quicbaas init officer list`, `status` | `--server` |
| `quicbaas init claim-cert` | `--username`, `--csr-key` and `--output` (file) required; `--server`, `--spki-pin` |
| `quicbaas init claim-share` | `--server`, `--tls-cert`, `--tls-key`, `--username`, `--output` (file) |
| `quicbaas init sign-csr` | `--username`, `--so-pin`/`--so-pin-file`, `--csr`, `--role`; all required. The certificate goes to standard output |
| `quicbaas init enroll-external-officer` | `--server`, `--username`, `--cert` or `--pubkey`, `--share-index` (`0`), `--auth-factor` (`mtls`, `webauthn`, `piv`) |

`quicbaas ceremony` has `status`, `claim-cert`, `claim-share`, `sign-csr` and
`enroll-external-officer` with the same flags. The order of the ceremony is in
[bootstrap/cli.md](../bootstrap/cli.md).
