# Authorization — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: exported surface, invariants, errors, configuration, tests. Feature folder: `docs/authorization/`.

The ABAC policy language, its condition operators, variables, resource
patterns and evaluation order are go-qrdb's; see
[policy schema](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md#policy-schema) and
[decorator semantics](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md#decorator-semantics).
This page covers the go-quicbaas policy engine that stores policies per tenant
and feeds them to go-qrdb ([architecture](architecture.md#the-abac-policy-store)).

## Exported surface: `iam.PolicyEngine` (`pkg/iam/policy.go`)

| Method | Contract |
|---|---|
| `CreatePolicy` | validate (the policy's tenant must equal the request tenant), check the tenant's policy quota, refuse an existing name with `*PolicyExistsError`, persist through `PolicyStorage`, call `ABACSync.Sync`, then invalidate the tenant's cache. If the sync fails, the policy is deleted and the sync error returned; if that delete also fails, the sync error is joined with `*PolicyRollbackError` |
| `UpdatePolicy` | refuse a flagged entry (`Policy.LoadError` set), validate, refuse a tenant mismatch, return `*PolicyNotFoundTypeError` for a missing policy, persist, sync, invalidate. If the sync fails, the previous policy is restored and the sync error returned |
| `DeletePolicy` | return `*PolicyNotFoundTypeError` for a missing policy, delete, sync, invalidate. If the sync fails, the policy is re-created and the sync error returned |
| `GetPolicy`, `ListPolicies` | read from `PolicyStorage` |
| `ValidatePolicy` | `nil` → `*InvalidPolicyError`; otherwise `Policy.Validate` |
| `Evaluate`, `TestPolicy` | ask the `RBACAuthorizer`, the go-qrdb decision; a missing subject ID or authorizer is a deny, not an error. An authorizer that is also an `AttributedAuthorizer` decides and names the matched policy and rule in one step |
| `SimulatePolicy` | delegates to `PolicySimulator`; with none configured returns `*PolicySimulatorUnavailableError` |
| `GetEffectivePermissions` | one authorizer check per resource pattern and action; actions default to `create`, `read`, `update`, `delete`, `list`, `admin`, `*` |
| `ClearCache` | empties the decision cache |
| `SyncABAC` | full reload of go-qrdb's decorator; `server.initializeIAMComponents` calls it once at startup, and the server calls it again each time a tenant's barrier opens |

The seams carry no go-qrdb import into `pkg/iam`; `pkg/server` injects them
through `PolicyEngineOptions` (`pkg/server/iam_init.go`):

| Option / seam | Production implementation |
|---|---|
| `Storage` (`PolicyStorage`) | `BackendStorage` |
| `RBACAuthorizer` | `qrdbPEPRBACAuthorizer` → the embedded node's RBAC decision |
| `AllowAttributor`, `AttributedAuthorizer` | also `qrdbPEPRBACAuthorizer` (`AllowedBy`, `AuthorizeAttributed`): name the policy and rule that allowed a request |
| `ABACSync` | `qrdbABACSync` → go-qrdb's ABAC reloader, every tenant plus `SystemTenantID`; a sealed tenant is loaded as one deny policy |
| `PolicySimulator` | `qrdbPolicySimulator` → a scratch decorator holding the one draft policy |
| `Quota` | the tenant manager (`QuotaResourcePolicies`) |

## Invariants

- go-qrdb makes every decision; `pkg/iam` never evaluates a rule itself.
- go-qrdb's decorator holds the full stored set after a successful mutation.
  A reload go-qrdb rejects leaves the previous set in force, and the engine
  undoes the storage write. On update and delete the undo's own error is
  discarded; on create it is returned as `*PolicyRollbackError`.
- A sealed tenant's policies cannot be read and do not fail the sync. A deny
  policy (`tenant-sealed`, rule `tenant-sealed-policies-not-loaded`) stands in
  and denies every request in that tenant except on `tenant_barrier`, until the
  reload after the unseal. A failure to read the system tenant's policies fails
  the sync.
- `policyToABAC` copies `iam.Policy` onto go-qrdb's ABAC policy field for
  field; a field added to one schema must be added to the other.
- Only the subject ID, tenant, roles and string-valued attributes reach go-qrdb
  (`subjectToQRDBIdentity`); there is no request context.

## Write-Time Limits

go-qrdb's ABAC engine evaluates flat expression conditions only, and a stored
policy has one `spec.subjects` selector, no targets, no policy-level effect
and no enabled flag: it is enabled and denies by default. QuicBaaS refuses a
policy write it cannot hand to the engine whole, because storing part of a
policy would grant more than the policy says. A refused write stores nothing.
Request formats are in the [API reference](api.md).

Server transports are REST, gRPC, MCP and the SDK's embedded transport. The
SDK's QUIC transport rides REST and its Unix transport rides gRPC, so each
refuses what the transport under it refuses.

- **Nested conditions.** A `when` or `unless` entry that sets `and`, `or` or
  `not` fails on create, update and import on every transport: every write
  ends in `PolicyEngine` → `Policy.Validate`. The error is
  `ErrConditionNested` (`ErrValidation` class); `*iam.NestedConditionError`
  names the field and index. REST returns 400, gRPC `InvalidArgument`, MCP
  and embedded invalid input. Write the logic inline in one expression:
  `subject.role == admin or resource.owner == subject.id`.
- **Conditions that do not parse.** A quoted value in a condition is a JSON
  string in double quotes: `subject.attributes.department == "engineering"`.
  In YAML, put the whole expression in single quotes. On create, update and
  import, `PolicyEngine` compiles the policy alone before it is stored
  (`iam.PolicyChecker`, implemented by `qrdbABACSync`). One that does not
  compile, for example because a value is in single quotes, fails with
  `ErrPolicyInvalid` (`ErrValidation` class) and `*iam.InvalidPolicyError`,
  whose reason gives the byte offset. The client status is as for nested
  conditions.
- **Strict `spec_yaml`.** `iam.ParsePolicyYAML` decodes with known keys only,
  on create, update and validate on every server transport (REST, gRPC, MCP,
  embedded). An unknown key, a
  typo, `all:`/`any:`/`none:` (also `none:` next to an `expression`),
  rule-level `subjects:` and a bare-string condition fail with
  `*iam.PolicyYAMLError` (`ErrPolicyInvalid`, `ErrValidation` class); the
  client status is as for nested conditions. The YAML is a full document
  only when it sets both `apiVersion` and `kind`, otherwise it is the `spec`
  alone. The tenant always comes from the request. A full document's
  `metadata.name` must equal the requested name (`iam.CheckPolicyName`,
  `*iam.PolicyNameMismatchError`). Only `spec_yaml` is read this way: a whole
  policy document sent as JSON with an `apiVersion` (a REST body, an MCP
  `policy` object) is decoded without the known-keys check, and an unknown key
  in it is ignored.
- **Stored records load strictly.** `BackendStorage` decodes a stored policy
  record with known keys only. A record with unknown keys, or one that does
  not decode, is never applied, so it denies. Storage `GetPolicy` returns
  `*iam.StoredPolicyDecodeError` (`ErrPolicyRecordInvalid`, `ErrInternal`
  class). The engine's `GetPolicy` and `ListPolicies` return a flagged entry
  in its place (its name, no rules, `Policy.LoadError` set) instead of
  dropping it. Each load logs a WARN naming the tenant, the policy and the
  unknown keys. The ABAC sync never converts a flagged entry's rules: it
  stands in a deny-all policy (rule `stored-record-not-applied`) scoped to
  the record's tenant, so every request in that tenant is denied until the
  record is repaired or deleted. A record whose tenant is unknown is scoped
  to the system tenant and denies everywhere. A simulate on a flagged entry
  fails with its decode error, and an export refuses the tenant with the
  decode error. The engine
  refuses to update with a flagged entry itself (a get-then-patch writer
  cannot write it back); an update with a corrected document, a batch import
  of the same name with `UpdateExisting`, and a delete all still reach the
  record.
- **Finding and repairing a flagged record (operators).** Find it in two
  places. One is the WARN log line naming the tenant, the policy and the
  unknown keys. The other is the policy get and list responses, which carry
  `load_error` with `reason` and `unknown_keys` (key paths such as
  `spec.rules[0].bogus`, never values) on every transport: REST, gRPC
  (`Policy.load_error`), MCP, and embedded, and in the SDK as
  `Policy.LoadError`. A REST get of a flagged record returns 200 with the
  flagged entry. Repair it by sending a corrected document in `spec_yaml`
  with a gRPC `UpdatePolicy`, a REST `PUT` or an MCP update, or with a batch
  import with `UpdateExisting`. The record
  is replaced, a get returns it whole without `load_error`, and evaluation
  applies it. A malformed document is refused and the flagged record stays
  as it was. Or remove the record with a policy delete (every transport).
  An update without `spec_yaml` cannot repair a flagged record. Authorization for these calls is
  go-qrdb's, unchanged.
- **Policy-level effect and enabled.** An effect other than deny, or
  `enabled` other than true, is refused before any request is sent by the
  SDK gRPC and MCP transports (invalid input, from `policyfields`), and by
  the server MCP tools (`api.InvalidFormatError` on `policy.effect` or
  `policy.enabled`, invalid input). Embedded create refuses an effect other
  than deny; embedded update also refuses `enabled` false and a non-zero
  version. Both return `UnsupportedPolicyFieldError` (invalid input).
  `CreatePolicyRequest.Enabled` is a plain bool, so embedded create and the
  omitted-when-false SDK encoding cannot tell `false` from unset; that
  policy is stored enabled. A non-zero `UpdatePolicyRequest.Version` fails
  in the SDK with `PolicyVersionUnsupportedError`.
- **Structured SDK fields.** The SDK gRPC transport sends `spec_yaml` and the
  structured rules. It refuses, with invalid input naming the field and no
  request sent, `Conditions`, `Targets`, each rule's `Subjects`,
  `Conditions` and `Description`, an action's `Negate`, and a resource's
  `Type`, `Attributes` and `Negate`. The server gRPC create and update take
  `spec_yaml` or rules, not both. The SDK MCP transport carries only
  `spec_yaml`: it refuses `Rules`, `Targets` and `Conditions`. Embedded
  create and update refuse `Conditions`, `Targets`, each rule's
  `Conditions`, `Subjects` and `Description`, an action's `Negate`, and a
  resource's `Type`, `Attributes` and `Negate` with
  `UnsupportedPolicyFieldError`, even alongside `spec_yaml`. REST sends the whole body.
- **Server MCP policy tools.** In the SDK format (no `apiVersion`), a
  `policy` key other than `name`, `description`, `labels`, `priority`,
  `spec_yaml`, `version`, `enabled` and `effect` fails with
  `api.InvalidFormatError` on `policy.<key>` (invalid input). Create and
  validate require `spec_yaml` (`api.RequiredFieldError`), since a rule-less
  policy is never what the caller described. An update without `spec_yaml`
  changes only description, labels and priority.

## Errors

| Error | When |
|---|---|
| `*InvalidPolicyError` | `ValidatePolicy(nil)`, or the policy's tenant differs from the request tenant |
| `*PolicyExistsError` | `CreatePolicy` with a name already stored for the tenant |
| `*PolicyNotFoundTypeError` | `UpdatePolicy` or `DeletePolicy` on a name not stored for the tenant |
| `*PolicyRollbackError` | `CreatePolicy`: the sync failed and deleting the stored policy failed too; joined with the sync error |
| `IAMError` `ErrPolicyInvalid` | `Policy.Validate`: no `apiVersion`, `kind` not `Policy`, no `metadata.name` or `metadata.tenant`, no rules, or an invalid rule (with `index` and `rule_name` context) |
| `IAMError` `ErrInvalidCheckRequest` | `GetEffectivePermissions` with no request, subject or resource patterns; `SimulatePolicy` with no request, policy or check request |
| `*PolicySimulatorUnavailableError` | `SimulatePolicy` with no simulator |
| `*QRDBNodeClientUnavailableError` | `qrdbPEPRBACAuthorizer` or the gRPC authorizer before the embedded node is up |

## Configuration

None. The engine has no authorization settings: the server always composes it
over the embedded go-qrdb node.

## Tests

- `pkg/iam/policy_test.go`: `TestPolicyEngine_*` for CRUD, validation,
  `Evaluate`, `TestPolicy` and cache invalidation.
- `pkg/iam/session_test.go`: `TestPolicyEngine_SimulatePolicy_*` and
  `TestPolicyEngine_GetEffectivePermissions_*`.
- `pkg/server/pep_rbac_authorizer_test.go`, `abac_sync_test.go`,
  `abac_simulator_test.go`, `abac_stored_policy_test.go` and
  `abac_allow_attribution_test.go` cover the go-qrdb adapters.

## See also

- [Architecture](architecture.md) · [API](api.md) · [CLI](cli.md) · [user guide](user.md)
