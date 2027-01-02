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

## Verbs

### status

```bash
quicbaas barrier status
quicbaas barrier status --output json
```

The table shows the state, the strategy, whether it is hardware-backed, and the
time of initialisation.

### Bringing the barrier up

There is no `init` or `init-shamir` verb. go-qrdb brings the system barrier up
only through the init ceremony, and refuses a separate initialise:

```bash
# One passphrase, on the server host, before the first start.
quicbaasd init --barrier-strategy passphrase
# Custody split between officers, on a server in the sealed window.
quicbaas init initialize --threshold 2 --so alice:alice.csr --so bob:bob.csr
```

`quicbaas init initialize` also needs both PINs; see
[Ceremony verbs](#ceremony-verbs) and
[the Shamir flow](../bootstrap/cli.md#shamir-the-ceremony-flow). No verb of this
group submits a share. The `rekey`, `unseal-shares`, `root-token` and
`recovery recover` verbs left with the go-qrdb operations they served.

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
| `--threshold` | `0` | Keys needed to recover, at least 2 |
| SO PIN flags | | Required when an SO PIN is set on the server |

```bash
quicbaas barrier recovery generate --threshold 2 --so-pin-file /run/secrets/so-pin
```

The command takes no total: one key is sealed to each enrolled recovery officer,
and `--threshold` of them are needed to recover. The keys are not printed.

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
| `quicbaas init officer register` | `--server`, `--username`, `--csr`, `--output` (file), `--auth-factor`, `--auth-ref` |
| `quicbaas init officer list`, `status` | `--server` |
| `quicbaas init claim-cert` | `--username`, `--csr-key` and `--output` (file) required; `--server`, `--spki-pin` |
| `quicbaas init claim-share` | `--server`, `--tls-cert`, `--tls-key`, `--username`, `--output` (file) |
| `quicbaas init sign-csr` | `--username`, `--so-pin`/`--so-pin-file`, `--csr`, `--role`; all required. The certificate goes to standard output |
| `quicbaas init enroll-external-officer` | `--server`, `--username`, `--cert` or `--pubkey`, `--share-index` (`0`), `--auth-factor` (`mtls`, `webauthn`, `piv`) |

`quicbaas ceremony` has `status`, `claim-cert`, `claim-share`, `sign-csr` and
`enroll-external-officer` with the same flags. The order of the ceremony is in
[bootstrap/cli.md](../bootstrap/cli.md).
