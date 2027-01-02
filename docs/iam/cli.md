# IAM — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/iam/`.

`quicbaas iam` manages tenants, users, roles, OAuth applications, policies, MFA, sessions, federation, delegated administration, GDPR requests and the audit log. `quicbaas auth` logs the operator in.

## Global flags

| Flag | Default | Description |
|------|---------|-------------|
| `--tenant <id>` | the system tenant | Tenant the command acts in (root flag) |
| `--output <format>` | `table` | `json`, `yaml` or `table` |
| `-y, --yes` | `false` | Skip confirmation prompts |

## tenant

| Verb | Flags |
|------|-------|
| `tenant create <id>` | `--name` (required), `--max-users` (0 = unlimited), `--mfa-required` |
| `tenant provision <id>` | `--name` (defaults to the ID), `--isolation-type` (required in practice: the server accepts only `prefix`; empty means `barrier`, and `barrier`, `volume` and `raft` are refused with `ProvisionBarrierIsolationError`), `--admin-username` (defaults to `admin`), `--admin-enrollment` (`cert` or `invite`, default `cert`), `--admin-csr <path>` (required for cert enrollment), `--admin-cert-out <path>` (cert enrollment), `--invite-expiry-hours` (0 = server default; invite enrollment) |
| `tenant get <id>` | |
| `tenant update <id>` | `--name`, `--max-users`, `--mfa-required`; at least one is required |
| `tenant delete <id>` | Deletes the tenant and its resources |
| `tenant list` | |
| `tenant barrier status`, `init`, `unseal`, `unseal-share`, `seal`, `officer list`, `officer status` | The tenant's own barrier; flags in [Multi-tenancy CLI](../multi-tenancy/cli.md#quicbaas-iam-tenant-barrier) |

```bash
quicbaas iam tenant create acme-corp --name "Acme Corp" --max-users 1000 --mfa-required
quicbaas iam tenant provision acme-corp --isolation-type prefix --admin-enrollment invite --invite-expiry-hours 48
```

## user

A new user is `pending` until they enroll a hardware authenticator (passkey, security key or PIV card); there is no password.

A user create names at least one role on every transport. An account with no role is permitted nothing, so the server refuses a create that names none, and no user is written.

| Verb | Flags |
|------|-------|
| `user create <email>` | `--name` (required), and at least one role: `--roles a,b` or `--role` (one role, instead of `--roles`) |
| `user get <user-id>` | |
| `user update <user-id>` | `--name`, `--roles a,b` (replaces the user's roles); at least one is required |
| `user delete <user-id>` | |
| `user list` | `--role` (filter) |
| `user approve <user-id>` | Approve a pending self-registered user |
| `user reject <user-id>` | Reject a pending self-registered user; `--reason` (optional, recorded in the audit log) |
| `user suspend <user-id>`, `user unsuspend <user-id>` | Fail with `UserSuspensionUnsupportedError`, exit non-zero and change nothing: go-qrdb serves no suspension call yet |
| `user role assign`, `user role revoke` | `--user`, `--role` |
| `user role-binding list <user-id>` | |
| `user role-binding add <user-id>`, `user role-binding remove <user-id>` | `--role` (required), `--binding-tenant` (default: the user's tenant) |

```bash
quicbaas iam user create alice@acme.com --tenant acme-corp --name "Alice" --roles admin,developer
quicbaas iam user reject user_abc123 --tenant acme-corp --reason "Policy violation"
```

`user update --roles` replaces the user's roles; roles not listed are revoked. A
listed role the user does not have is assigned, and missing roles are assigned
before any role is revoked. An empty list or a blank entry is refused before
anything is changed: use `quicbaas iam user role revoke` to remove a role.

Users, roles and role bindings are go-qrdb's; see the
[go-qrdb identity and RBAC CLI](https://github.com/automate-the-things/go-qrdb/blob/main/docs/identity-rbac/cli.md)
and [go-qrdb roles](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/roles.md).

<a id="role-management"></a>

## role

| Verb | Flags |
|------|-------|
| `role create <id>` | `--name` (required), `--description` (the role record stores neither: the role's name is its ID until `role update --name` changes it), `--permissions a,b` (permissions the role grants) |
| `role get <id>`, `role get --name <name>` | `--name` looks the role up by its name in the tenant; give an ID or `--name`, not both |
| `role delete <id>`, `role list` | |
| `role update <id>` | `--name` (renames the role; its ID stays), `--description` (not stored), `--permissions a,b` (replaces the current list; an empty `--permissions=` is refused as invalid input, because the flag cannot empty a role's permissions); at least one is required |
| `role reconcile` | Reconcile the built-in roles onto this build's definitions |
| `role assign [<user-id> <role-id>]`, `role revoke [<user-id> <role-id>]` | Positional arguments, or `--user` and `--role` |

```bash
quicbaas iam role get --name auditor --tenant acme-corp
quicbaas iam role update auditor --tenant acme-corp --name senior-auditor --permissions users:read,roles:read
```

`role get --name` reports a name that only another tenant's role holds as not found, like a name no role
holds. gRPC and Unix refuse role administration, this lookup included.

## app

| Verb | Flags |
|------|-------|
| `app register` | `--name` (required), `--redirect-uri` (one URI), `--redirect-uris a,b`, `--resource-prefix` |
| `app get <client-id>`, `app delete <client-id>`, `app list` | |
| `app update <client-id>` | `--name`, `--redirect-uri`, `--redirect-uris`; at least one is required |
| `app rotate-secret <client-id>` | Issue a new client secret |

```bash
quicbaas iam app register --name my-app --tenant acme-corp --redirect-uris "https://myapp.example.com/callback"
```

## policy and pep

Policy decisions are go-qrdb's
([ABAC Authorization Decorator](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md));
see [Authorization (ABAC) and the PEP](architecture.md#authorization-abac-and-the-pep).

| Verb | Flags |
|------|-------|
| `policy apply` | `-f, --file` (YAML policy) |
| `policy update` | `-f, --file` (YAML policy of the same form) |
| `policy validate` | `-f, --file` |
| `policy get <name>`, `policy delete <name>`, `policy list` | |
| `policy test` | `--subject <json>`, `--action`, `--resource` |
| `pep check` | `--subject <json>`, `--action`, `--resource`, `--context <json>` (`POST /api/v1/iam/check`) |
| `pep check-batch` | `-f, --file` holding `{"requests": [{"subject": {...}, "action": "...", "resource": "...", "context": {...}}]}` (`context` is optional) (`POST /api/v1/iam/check/batch`) |

```yaml
apiVersion: iam.quicbaas.io/v1
kind: Policy
metadata:
  name: order-access
  tenant: acme-corp
spec:
  subjects:
    authenticated: true
  rules:
    - name: read-own
      effect: allow
      actions: [read]
      resources:
        - orders/**
```

`policy update` replaces the stored policy that `metadata.name` and
`metadata.tenant` select; it cannot rename or move a policy. The file's spec
replaces the stored spec. `metadata.description`, `metadata.labels` and
`metadata.priority` replace the stored values when set; one left out keeps its
stored value.

`subjects` takes `users`, `groups`, `roles`, `services`, `match`, `authenticated` and `any`; a rule takes `name`, `effect`, `priority`, `actions`, `resources`, `when` and `unless`.

## mfa

TOTP MFA; the routes are in [API: MFA API](api.md#mfa-api). `--user` is required on every `mfa` verb.

| Verb | Flags |
|------|-------|
| `mfa status`, `mfa disable` | |
| `mfa enroll` | `--method` (default `totp`) |
| `mfa verify <enrollment-id>` | `--code` (required) |
| `mfa backup-codes status`, `mfa backup-codes generate` | |

## session

| Verb | Flags |
|------|-------|
| `session list` | `--limit`, `--user` |
| `session get <id>`, `session revoke <id>` | |
| `session revoke-all` | `--keep-current`, `--user` |

## webauthn

| Verb | Flags |
|------|-------|
| `webauthn list` | `--user` (required) |
| `webauthn delete` | `--user` (required), `--credential <id>` or `--all` |

## invite

`--token` (required) names the invite on both verbs.

| Verb | Flags |
|------|-------|
| `invite show` | Shows the invite's public metadata |
| `invite activate-piv` | `--cert <path>` (required): activate the invited user with a PIV certificate |

## provider and identity

| Verb | Flags |
|------|-------|
| `provider create`, `provider operator` | `--provider` (preset: `google`, `microsoft`, `azure`, `okta`, `auth0`, `github`, `gitlab`, `keycloak`), `--domain` (required for `okta`, `auth0`, `azure`, `keycloak`), `--provider-id`, `--name`, `--type`, `--client-id`, `--client-secret`, `--issuer-url`, `--scopes`, `--auto-provision`, `--allow-linking` (needs `--allowed-email-domains`), `--allowed-email-domains`, `--default-roles`. For `keycloak`, `--domain` is the server alone (`keycloak.example.com`, realm `master`) or with a realm (`keycloak.example.com/realms/myrealm`). `operator` registers a system-tenant SSO provider |
| `provider get`, `provider delete` | `--provider-id` |
| `provider update` | `--provider-id`, `--name`, `--client-id`, `--client-secret`, `--issuer-url`, `--scopes`, `--enabled` (default `true`), `--auto-provision`, `--allow-linking`, `--allowed-email-domains`, `--default-roles`; at least one besides `--provider-id` is required |
| `provider list` | |
| `identity link` | `--user-id`, `--provider-id`, `--auth-code` |
| `identity unlink` | `--user-id`, `--provider-id` |
| `identity list` | `--user-id` |

```bash
quicbaas iam provider create --tenant acme-corp --provider okta --domain acme \
  --client-id <id> --client-secret <secret> --auto-provision
```

## admin

| Verb | Flags |
|------|-------|
| `admin assignment create` | `--user`, `--role`, `--tenant-ids`, `--permissions`, `--denied-permissions`, `--expires-at` (RFC 3339), `--granted-by` |
| `admin assignment get`, `admin assignment delete` | `--assignment-id` |
| `admin assignment update` | `--assignment-id`, `--role`, `--tenant-ids`, `--permissions`, `--denied-permissions`, `--expires-at`, `--active` |
| `admin assignment list` | `--user`, `--role`, `--active-only` |
| `admin check-permission` | `--user-id`, `--permission`, `--tenant-id`, `--resource-type`, `--resource-id` |
| `admin impersonate start` | `--target-user-id`, `--tenant-id`, `--reason`, `--duration` (default `1h`) |
| `admin impersonate end` | `--session-id` |
| `admin impersonate list` | `--admin-user-id` |

## gdpr

| Verb | Flags |
|------|-------|
| `gdpr consent grant` | `--user-id`, `--purpose`, `--version` |
| `gdpr consent withdraw`, `gdpr consent get` | `--user-id`, `--purpose` |
| `gdpr consent list` | `--user-id` |
| `gdpr export request` | `--user-id`, `--format` (`json`, `csv` or `xml`; default `json`) |
| `gdpr export status` | `--export-id`, `--user-id` |
| `gdpr deletion request` | `--user-id`, `--reason`, `--grace-period-days` (default 30) |
| `gdpr deletion cancel`, `gdpr deletion status` | `--deletion-id`, `--user-id` |

## audit

| Verb | Flags |
|------|-------|
| `audit query` | `--event-type`, `--category`, `--outcome`, `--actor`, `--resource`, `--start-time`, `--end-time`, `--limit` (default 100), `--offset` |
| `audit get <event-id>` | |

---

## quicbaas auth

`quicbaas auth` mirrors go-qrdb's `qrdb auth` verb for verb; the factor model,
the verbs and the last-factor rule are documented once in
[go-qrdb auth-factors CLI](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth-factors/cli.md). The
client-side FIDO2 and PIV proofs come from go-xkms
([WebAuthn CLI](https://github.com/automate-the-things/go-xkms/blob/main/docs/webauthn/cli.md),
[PIV smart card CLI](https://github.com/automate-the-things/go-xkms/blob/main/docs/piv-smartcard/cli.md)). This
section lists QuicBaaS's flags.

All verbs go through `Security().Auth()`; the global `--transport` flag picks
the transport. Source: `cmd/quicbaas/canonical.go` (wiring),
`cmd/quicbaas/canonical_auth_login.go` and `cmd/quicbaas/canonical_auth.go`.

### Verb summary

| Verb | Purpose |
|------|---------|
| `login` | Unified login (`BeginLogin` / `FinishLogin`) |
| `logout` | Revoke the current token server-side and remove the local file |
| `status` | Show the current session |
| `factor list [--user <id>]` | List enrolled factors |
| `factor add` | Enroll a factor |
| `factor remove <id> [--force]` | Remove a factor; `--force` allows the last one |
| `factor rotate <id>` | Replace a factor; takes the `factor add` flags |
| `factor relabel <id> --label <s>` | Change a factor's label |
| `login-info` | Legacy informational login (`cmd/quicbaas/auth.go`; `--token-file`, `--no-store`) |

Factor types are `fido2`, `piv` (go-xkms local backend: `file`, `pkcs11` or
`tpm2`; smart cards through `pkcs11`, no PC/SC) and `mtls`.

### login

```bash
# Auto-discovery: client cert, then FIDO2 device, then local PIV slot
quicbaas auth login --username alice@example.com

quicbaas auth login --username alice@example.com --method fido2

quicbaas auth login --username alice@example.com --method piv \
  --piv-backend pkcs11 --pkcs11-module /usr/lib/libykcs11.so --pin 123456

quicbaas auth login --method mtls --client-cert client.pem
```

| Flag | Default | Description |
|------|---------|-------------|
| `--method <name>` | auto-discover | `mtls` / `fido2` / `piv` |
| `--username <s>` | (none) | Username (subject) |
| `--factor <id>` | (none) | Enrolled factor id |
| `--client-cert <path>` | first of `~/.quicbaas/admin.pem`, `~/.platformctl/admin.pem`, `~/.config/platformctl/admin.pem` | Client certificate PEM (`mtls`) |
| `--device <path>` | first connected | FIDO2 HID device (`fido2`) |
| `--origin <url>` | `https://<server-issued rpId>` | WebAuthn origin (`fido2`) |
| `--piv-backend <name>` | `file` | `file` / `pkcs11` / `tpm2` (`piv`) |
| `--piv-dir <path>` | `~/.quicbaas/piv` | Key/cert directory (`file` backend) |
| `--pkcs11-module <path>` | (none) | PKCS#11 library (`pkcs11` backend) |
| `--pkcs11-token <label>` | (none) | PKCS#11 token label (`pkcs11` backend) |
| `--slot <id>` | `9a` | PIV slot (`piv`) |
| `--pin <s>` | `$QUICBAAS_USER_PIN` | PKCS#11 User PIN (`pkcs11` backend) |
| `--token-path <path>` | `~/.quicbaas/token` | Directory the session token is stored in |
| `--show-token` | `false` | Also print the token to stdout |
| `--save-token` | `false` | Deprecated and ignored; the token is always stored |

`login` always stores the token and prints nothing secret by default
(#58). A login whose token cannot be stored fails.

### logout and status

| Verb | Flag | Default | Description |
|------|------|---------|-------------|
| `logout`, `status` | `--token-file <path>` | `~/.quicbaas/token` | Token store directory |
| `status` | `--output <format>` | `table` | `json` or `table` |

### factor add and factor rotate

```bash
quicbaas auth factor add --type fido2 --label "Laptop passkey"
quicbaas auth factor add --type piv --label "Corporate ID" --piv-backend file --slot 9a
quicbaas auth factor add --type mtls --label "Service: ingest" --cert svc-ingest.crt
quicbaas auth factor rotate <factor-id> --type fido2 --label "Replacement passkey"
```

| Flag | Default | Description |
|------|---------|-------------|
| `--type <factor>` | (required) | `fido2` / `piv` / `mtls` |
| `--label <string>` | (required) | Factor label |
| `--user <id>` | current user | Subject to enroll for |
| `--tenant <id>` | (none) | Tenant ID |
| `--cert <path>` | (none) | Certificate PEM (`mtls`) |
| `--device <id>` | first connected | FIDO2 device (`fido2`) |
| `--origin <url>` | `https://<rp-id>` | WebAuthn origin (`fido2`) |
| `--piv-backend <name>` | `file` | `file` / `pkcs11` / `tpm2` (`piv`) |
| `--piv-dir <path>` | `~/.quicbaas/piv` | Key/cert directory (`file` backend) |
| `--slot <id>` | `9a` | PIV slot (`piv`) |
| `--pin <s>` | (none) | PKCS#11 User PIN (`pkcs11` backend) |
| `--pkcs11-module <path>` | (none) | PKCS#11 library (`pkcs11` backend) |
| `--pkcs11-token <label>` | (none) | PKCS#11 token label (`pkcs11` backend) |

`factor list` takes `--user`, `factor remove` takes `--force`, and
`factor relabel` takes `--label`.

### Errors

| Type | When |
|------|------|
| `NoFactorsAvailableError` | `login` auto-discovery finds no client cert, FIDO2 device or local PIV certificate |
| `InvalidFactorTypeError` | `factor add` / `rotate` without `--type` or with an unknown type |
| `MissingLabelError` | `factor add` / `rotate` / `relabel` without `--label` |
| `MissingFactorIDError` | `factor remove` / `rotate` / `relabel` without a factor ID |
| `InvalidPIVBackendError` | `--piv-backend` is not `file` / `pkcs11` / `tpm2` |
| `PIVPINRequiredError` | The `pkcs11` PIV backend has no PIN: `login --method piv` without `--pin` or `QUICBAAS_USER_PIN`, `factor add` / `rotate` without `--pin` |

Removing the last factor without `--force` is refused by go-qrdb
(`LastFactorError`).

### See also

- [SDK `Security().Auth()`](../ssh/engineering.md#auth--authservice)
- [IAM architecture](architecture.md)
