# Multi-Tenancy — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag for tenant lifecycle and per-tenant barrier control.
> Feature folder: `docs/multi-tenancy/`.

Do not confuse the tenant commands with the system barrier's.

- `quicbaas iam tenant …` — tenant lifecycle.
- `quicbaas iam tenant barrier …` — the **tenant's own** encryption barrier.
- `quicbaas barrier …` — the **system** barrier protecting the control plane.
  Different feature, different keys, different blast radius. See
  [`../barrier/cli.md`](../barrier/cli.md).

Sealing a tenant barrier makes that tenant's data unreadable until it is
unsealed again. Sealing the system barrier stops the control plane.

## `quicbaas iam tenant`

| Verb | Positional | Purpose |
|---|---|---|
| `create <id>` | tenant id | Create a tenant |
| `provision <id>` | tenant id | Create a tenant, its Admin role and its admin in one step |
| `get <id>` | tenant id | Read one tenant |
| `list` | — | List tenants |
| `update <id>` | tenant id | Modify a tenant |
| `delete <id>` | tenant id | Remove a tenant |

`create` and `update` take these flags. `create` requires `--name`; `update`
requires at least one of them.

| Flag | Default | Description |
|---|---|---|
| `--name` | — | Display name |
| `--max-users` | `0` on `create` | Maximum number of users, `0` for unlimited. Recorded in the tenant's settings; creating a user does not check it |
| `--mfa-required` | `false` | Records in the tenant's settings that MFA is required for all users |

`create` has no isolation flag: its tenants share the system barrier
(`prefix`). To choose another isolation type, use the
[API](api.md#tenant-lifecycle).

Inherited from the `iam` group:

| Flag | Type | Default | Description |
|---|---|---|---|
| `--output` | string | `table` | `json` and `yaml` print that format from `create`, `get`, `list`, `provision` and `update`; `table` and `raw` print text; any other value is refused. `delete` ignores the flag |
| `--yes`, `-y` | bool | `false` | Skip the prompt of `delete` |

Plus the root persistent flags — `--transport`, `--address`, `--tenant`,
`--timeout`, `--tls*` — documented in
[`../multiprotocol-api/cli.md`](../multiprotocol-api/cli.md).

### Examples

```bash
quicbaas iam tenant create acme-corp --name "Acme Corp"
quicbaas iam tenant update acme-corp --max-users 50
quicbaas iam tenant list --output json
quicbaas iam tenant get acme-corp
quicbaas iam tenant delete acme-corp --yes
```

`--tenant` (root, default `system`) selects the tenant a command *operates as*.
The positional `<id>` names the tenant being *acted on*. They are not the same
argument, and an administrative call typically sets neither to the other.

As the system tenant, a command that reads another tenant's data (users,
roles, policies, sessions, policy evaluations) is refused with 403. On another
tenant the system tenant has lifecycle access only: it may update the tenant
record, set its quotas and delete it, and it may invite the tenant's first
owner while the tenant has no active owner. Every other write to that tenant's
records (users, roles, applications, policies) is refused with 403. Suspend
and resume are not available over REST.

### `provision`

A system admin's one-step onboarding: the tenant, its tenant-scoped Admin
role, and the tenant admin. An empty isolation type means a per-tenant
`barrier` (`create` defaults to `prefix`), but the server accepts only
`--isolation-type prefix` and refuses the others with
`ProvisionBarrierIsolationError`; see [user.md](user.md).

| Flag | Default | Description |
|---|---|---|
| `--name` | tenant id | Display name |
| `--isolation-type` | `barrier` | `prefix`, `barrier`, `volume` or `raft`; only `prefix` is accepted |
| `--admin-username` | `admin` | Tenant admin login name |
| `--admin-enrollment` | `cert` | `cert` or `invite` |
| `--admin-csr` | — | Admin's PEM CSR file; required for `cert`, refused for `invite` |
| `--admin-cert-out` | — | Write the issued certificate here (mode 0600); `cert` only, otherwise printed |
| `--invite-expiry-hours` | server default | Invite lifetime; `invite` only |

```bash
quicbaas iam tenant provision acme-corp --isolation-type prefix --admin-csr admin.csr --admin-cert-out admin.crt
quicbaas iam tenant provision acme-corp --isolation-type prefix --admin-enrollment invite --admin-username alice
```

In `invite` mode the admin is created pending and the command prints a
single-use invite token once; deliver it over a secure channel. Flag
conflicts are refused locally before any call; the server's validation stays
authoritative. Redeem the token with [`quicbaas iam invite`](#quicbaas-iam-invite).

## `quicbaas iam invite`

Inspect and redeem the one-time invite that onboards a pending user, such as
the admin of a tenant provisioned in `invite` mode.

| Verb | Purpose |
|---|---|
| `show` | Print the invite's user, permitted auth methods and expiry; does not consume it |
| `activate-piv` | Bind a PIV certificate to the pending user and activate them; consumes the invite |

| Flag | Verbs | Description |
|---|---|---|
| `--tenant` | both | Root flag; the tenant the invite belongs to |
| `--token` | both | The invite token (required) |
| `--cert` | `activate-piv` | PEM X.509 certificate file (required) |
| `--output` | both | `table` or `json` |

```bash
quicbaas iam invite show --tenant acme-corp --token "$TOKEN"
quicbaas iam invite activate-piv --tenant acme-corp --token "$TOKEN" --cert piv.crt
```

`activate-piv` refuses a file that is not a PEM certificate before any call.
The certificate must chain to a root the server trusts, and the server's
validation is authoritative. FIDO2 activation is not on the CLI.

MCP has no invite tools, so both verbs fail with `--transport mcp`. Use any
other transport.

## `quicbaas iam tenant barrier`

| Verb | Purpose |
|---|---|
| `status` | Report the tenant barrier's state |
| `init` | Create the tenant's barrier under its chosen seal strategy |
| `unseal` | Unseal with the tenant's credential |
| `unseal-share` | Contribute one Shamir share toward a quorum unseal |
| `seal` | Seal the barrier: the tenant's data is unreadable until it is unsealed |
| `officer list` | List the tenant's Shamir officers |
| `officer status` | Report share/quorum status |

| Flag | Verbs | Description |
|---|---|---|
| `--tenant` | all | The tenant whose barrier to act on (required) |
| `--output` | `status`, `init`, `unseal-share`, `officer list` and `officer status` | `table` (default) or `json`; `yaml` is accepted and prints the table |
| `--strategy` | `init` | Required: `passphrase`, `shamir`, `pkcs11`, `tpm2`, `awskms`, `gcpkms`, `azurekv` or `vault` |
| `--shares`, `--threshold` | `init` | Shamir share count and quorum; the threshold is at least 2 and at most the share count |
| `--passphrase-stdin`, `--passphrase` | `init`, `unseal` | The passphrase; see below |
| `--share-stdin`, `--share` | `unseal-share` | One Shamir share |
| `--yes`, `-y` | `seal` | Required to seal |

### Examples

```bash
quicbaas iam tenant barrier status --tenant acme-corp
printf '%s' "$PP" | quicbaas iam tenant barrier init --tenant acme-corp \
    --strategy passphrase --passphrase-stdin
printf '%s' "$PP" | quicbaas iam tenant barrier unseal --tenant acme-corp --passphrase-stdin
printf '%s' "$SHARE" | quicbaas iam tenant barrier unseal-share --tenant acme-corp --share-stdin
quicbaas iam tenant barrier officer status --tenant acme-corp
```

`init` and `unseal` take the tenant passphrase on stdin
(`--passphrase-stdin`, preferred), in `QUICBAAS_BARRIER_PASSPHRASE`, or on
argv as `--passphrase`, in that precedence order. Prefer stdin: an argv
passphrase is readable by every process on the host for the life of the
call. See [the barrier CLI](../barrier/cli.md#passphrase).

### Behaviours to know

- **A tenant on a shared barrier has no barrier to manage.** These calls are
  rejected as entitlement violations. Granting a permission does not help.
- **`init` leaves the barrier unsealed.** After `init --strategy passphrase`,
  `status` reports the barrier initialized and unsealed, with strategy
  `passphrase`. No `unseal` follows it: an `unseal` before a `seal` is
  refused.
- **The barrier is the tenant's, not the operator's.** An operator holding
  neither the passphrase nor a Shamir quorum cannot unseal it, and there is no
  override. Over a network transport, every verb that changes the barrier needs
  a credential of that tenant; a system credential can only read the status.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Operation completed. |
| `1` | Rejected — bad arguments, missing entitlement, insufficient permission, unreachable server, or a seal/unseal that did not satisfy the strategy. |
