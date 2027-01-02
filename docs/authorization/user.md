# Authorization — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/authorization/`.

Roles, permissions and the decision itself are go-qrdb's. Read
[go-qrdb roles](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/roles.md) for the built-in roles and
what each may do, and the
[ABAC decorator](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md) for how a policy changes a
role-based decision. A request is decided within the tenant named by the
caller's OU.

## Prerequisites

- A running server and the `quicbaas` CLI connected to it.
- A caller whose roles grant the permission of each operation below. The
  permission of every operation is listed in
  [api.md](api.md#how-each-transport-reaches-the-decision).
- The tenant ID you work in. Every role verb takes `--tenant`.

## First run

Give a user a role, then check that the user can do what the role allows:

```bash
quicbaas iam role list --tenant <tenant-id>
quicbaas iam role assign <user-id> <role-id> --tenant <tenant-id>
quicbaas iam policy test --tenant <tenant-id> \
  --subject '{"id":"<user-id>","roles":["<role-id>"]}' \
  --resource <resource> --action <action>
```

A custom role is created with `quicbaas iam role create`. Every role verb is in
[cli.md](cli.md) and [iam/cli.md](../iam/cli.md#role-management).

## Common tasks

### Write a tenant ABAC policy

A policy is a YAML document in go-qrdb's
[policy schema](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md#policy-schema).
The CLI applies it to the tenant named in `metadata.tenant`. Validate it
before applying it:

```bash
quicbaas iam policy validate -f policy.yaml
quicbaas iam policy apply -f policy.yaml
```

`apply` creates the policy and fails if the name exists. To replace a stored
policy, run `quicbaas iam policy update -f policy.yaml`.

The server pushes every stored policy to go-qrdb on each change. If go-qrdb
rejects the new set, the apply fails and the previous policies stay in force.

Conditions see only the subject: its ID, tenant, roles and string-valued
attributes. Request context such as IP address or time of day is not passed,
so a condition on it never matches.

### Check a decision

`quicbaas iam policy test` (above) asks whether a subject is allowed under
the tenant's current policies. `quicbaas iam pep check` asks the same
question of the policy enforcement point; `quicbaas iam pep check-batch -f
requests.json` asks many at once. Both return go-qrdb's decision. `policy test`
sends only the subject's `id` and `roles`; to check a policy that reads another
subject attribute, use `pep check`.

An allow names the ABAC policy and rule that granted it in `matched_policy`
and `matched_rule`, but only to a caller allowed to see them. Who may see
them follows the authenticated caller, never the subject the check names: a
caller sees the names of its own tenant's policies, and a system-tenant caller
sees every name. When a system-tenant (platform-wide) policy grants the
request to a tenant caller, `matched_policy` reads `(system tenant policy)`
and `matched_rule` is empty; a grant by another tenant's policy reads
`(another tenant's policy)` the same way. A request with no authenticated
caller bound to a tenant sees only these labels. An RBAC grant leaves both
fields empty. The rule is stated with the PEP in
[IAM architecture](../iam/architecture.md).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| A request is denied | Find the operation's permission in [api.md](api.md#how-each-transport-reaches-the-decision). Check the caller's roles grant it (`quicbaas iam role get <role-id> --tenant <tenant-id>`), then run `quicbaas iam policy test` with the same subject. An ABAC deny overrides a role grant. |
| `validate` or `apply` refuses a nested condition | A `when` or `unless` entry may not set `and`, `or` or `not`. Write the logic in one expression, such as `subject.role == admin or resource.owner == subject.id`. |
| `validate` or `apply` refuses an unknown key | The document is read with known keys only. Fix the typo or remove the key; `all:`, `any:`, `none:` and rule-level `subjects:` are refused. |
| `apply` fails because the policy exists | `apply` only creates. Replace the stored policy with `quicbaas iam policy update -f policy.yaml`. |
| Every request in a tenant is denied | A stored policy could not be read. The server log has a WARN line naming the tenant, the policy and the unknown keys, and a policy get or list API response carries `load_error`. Replace it with a corrected document: `quicbaas iam policy update -f policy.yaml`. |
| Every request in a sealed tenant is denied | A sealed tenant's policies cannot be read, so every request except those on its barrier is denied. Unseal the tenant; its stored policies are then loaded. |
| A condition on IP address or time never matches | Request context is not passed to the decision; see [Write a tenant ABAC policy](#write-a-tenant-abac-policy). |

## See also

- [API](api.md) · [CLI](cli.md) · [architecture](architecture.md) · [engineering](engineering.md)
- [IAM policy API](../iam/api.md#policy-api)
