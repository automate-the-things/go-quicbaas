# Authorization — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/authorization/`.

Roles are managed with `quicbaas iam role`; there is no top-level
`quicbaas role`. The full IAM command set is in
[iam/cli.md](../iam/cli.md#role-management).

## Roles

Every role verb requires `--tenant`.

| Task | Command |
|------|---------|
| Create a custom role | `quicbaas iam role create <id> --name <name> [--description <text>] [--permissions <list>]` (`--name` is required) |
| Show a role by ID or by name | `quicbaas iam role get <id>`, or `quicbaas iam role get --name <name>` (not both) |
| Rename or redescribe a role, or replace its permissions | `quicbaas iam role update <id> [--name <name>] [--description <text>] [--permissions <list>]` (at least one flag) |
| Delete a role | `quicbaas iam role delete <id>` |
| List roles | `quicbaas iam role list` |
| Assign a role to a user | `quicbaas iam role assign <user-id> <role-id>`, or `--user <user-id> --role <role-id>` |
| Remove a role from a user | `quicbaas iam role revoke <user-id> <role-id>`, or `--user <user-id> --role <role-id>` |
| Converge built-in roles onto this build's definitions | `quicbaas iam role reconcile` |

```bash
quicbaas iam role create team-lead --tenant acme-corp --name "Team Lead"
quicbaas iam role assign user_abc123 team-lead --tenant acme-corp
```

`--permissions` takes a comma-separated list and sets the role's whole list. The
CLI has no verb to grant or revoke individual permissions on a role; ABAC rules
are managed with `quicbaas iam policy`.

## Policies

| Task | Command |
|------|---------|
| Store a policy from a file | `quicbaas iam policy apply -f <file>` |
| Replace a stored policy from a file | `quicbaas iam policy update -f <file>` |
| Check a policy file without storing it | `quicbaas iam policy validate -f <file>` |
| Show a policy | `quicbaas iam policy get <name> --tenant <tenant>` |
| Delete a policy | `quicbaas iam policy delete <name> --tenant <tenant>` |
| List policies | `quicbaas iam policy list --tenant <tenant>` |
| Ask for a decision under the stored policies | `quicbaas iam policy test --tenant <tenant> --subject <json> --action <action> --resource <resource>` |

`apply`, `validate` and `update` read the tenant from the document's `metadata.tenant`,
and fail when it is missing. `apply` creates the policy; a name already stored
for the tenant fails. The policy document is go-qrdb's ABAC schema; see
[engineering.md](engineering.md).

`test` sends only the subject's `id` and `roles`; any other key in `--subject`
is ignored. `pep check` sends every key as a subject attribute.

## Decision checks

| Task | Command |
|------|---------|
| Ask the policy enforcement point for one decision | `quicbaas iam pep check --tenant <tenant> --subject <json> --action <action> --resource <resource> [--context <json>]` |
| Ask for many decisions | `quicbaas iam pep check-batch --tenant <tenant> -f <requests.json>` |

## Common flags

The `iam` command group adds `--output` (`json`, `yaml` or `table`, default
`table`) and `--yes` / `-y` (skip confirmation prompts) to every verb above.
Of these verbs only `policy get` prints YAML; the others print their table form
for `yaml`. Only `role delete` and `policy delete` prompt.

## Permissions and roles

Permissions are go-qrdb's `resource:action` strings, plus the families
go-quicbaas contributes ([api.md](api.md#permissions-go-quicbaas-contributes-to-go-qrdb)).
Built-in roles, their permissions and which may be modified are go-qrdb's; see
[roles](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/roles.md) and
[built-in roles](https://github.com/automate-the-things/go-qrdb/blob/main/docs/identity-rbac/architecture.md#built-in-roles).
