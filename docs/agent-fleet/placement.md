# Agent Fleet — Placement, Drift and Actuation (design note)

> **Status: DESIGN** · Last verified: 2026-12-27
> The design for SPEC row `declarative-placement` (go-quicbaas#28, row issue
> #1681), built by salvaging the archived wp13 placement and wp14 actuation
> work (go-quicbaas#761) onto today's fleet code. P0 to P4 (the spec, its
> store, the host inventory, the drift report, their verbs on every transport
> and the consent ledger) are built, and so is the core of P5 (the actuator,
> the actuation ledger, the admission adapter, the relocator and the sweep the
> server runs; how it works is in
> [architecture.md](architecture.md#the-sweep-and-the-move)). Agent sessions are
> reported and not moved. Where a question needs the owner or the CA it is listed
> under [Open questions](#open-questions), not decided.

Placement says **where a class of work may run**, reports where it actually
runs, and moves it back when the two disagree. Three layers, each usable without
the next: a declarative **spec**, a read-only **drift report**, and an
**actuator** that moves fungible work on its own and everything else only on a
person's word.

## Desired-state model

A `PlacementSpec` places a workload class onto **hosts**:

| Field | Meaning |
|---|---|
| `name` | Identifies the spec within its tenant |
| `role` | What it places (see [classes](#actuation)); the archive's `workload_class` |
| `hosts` | The admissible hosts; empty means any host that passes the capability check |
| `required_capabilities` | All must be present on a host. A hard match, never a score |
| `profile` | An optional `FleetJobProfile` for the role. Admission sizes a move by it |
| `actuate` | False: report drift only. True: the actuator may move work |
| `generation` | Orders edits. A put that read generation N writes N+1 by compare-and-swap, so two racing edits cannot lose one silently. A withdraw leaves a tombstone, so a recreated spec continues the name's generations and never matches an old client's edit or an old grant |

The archive called the target a **node** (`PlacementNode`). This note says
**host**, because "fleet node" already names a registry record and bare "nodes"
is the Raft cluster's word ([naming](architecture.md#naming)).

**How it differs from the fleet registry.** The registry
(`FleetRegistry`, `FleetNode`) is *observed* state, one record per enrolled
daemon: who registered, which backend it serves, its capabilities, health and
`MaxConcurrentJobs`. A spec is *desired* state written by an operator. The
registry answers "what exists", the spec answers "where should this work be".
A registry record is not a host: several records can sit on one machine, so
placement reads the registry through an inventory adapter that groups records
by host before it compares anything (archive d40b48d1). The host is the host
component of `FleetNode.Host`, which is a daemon's dialable host:port
(`PlacementHostIdentity`), so daemons on one machine that differ only in port
are one host. Session locations (`HostAffinity`, also a daemon endpoint) map
through the same rule, and a spec's `hosts` name hosts, not endpoints: an
entry with a port is refused. One machine enrolled once under an IP and once
under a DNS name still counts as two hosts, because the registry holds no
verified machine identity to join them.

**Host affinity.** Today `WorkItem.HostAffinity` and `WithHostAffinity` /
`WithHostAffinityStrict` (`pkg/orchestration/host_affinity.go`,
`orchestrator.go`) are a *per-request* hint, filtered in
`ControlLoop.matchFleetNodeForTask`. `SessionRecord.HostAffinity` records where
a remote session landed. A spec is the *standing* rule that per-request hints do
not express. Actuation carries a move out as a re-spawn with strict affinity
to the destination host, so it adds no second routing path.

**Capacity admission.** `FleetAdmission.Admit` (#760) decides whether one host
has room *now*. A spec says which hosts are *permitted*. The two do not
substitute for each other. The drift report lists all the permitted
destinations, and the actuator asks admission about the destination
immediately before it orders a move. A refusal becomes a recorded outcome, never
an override.

## Roles, counts and profiles

The target shape (#28) is *"2 nodes for running agents and 5
nodes for running PRs and code reviews"*: a spec the operator tunes as hosts
are added, which the orchestrator then carries out. A `PlacementSpec` therefore
names its target in one of two ways, and never both:

| Field | Meaning |
|---|---|
| `role` | The workload class the spec places: `agent`, `ci`, `review`, … (the owner's word for the archive's `workload_class`) |
| `host_count` | How many admissible hosts carry the role. The actuator picks them, ordered by measured room |
| `hosts` | The named hosts that carry the role. A count is then implied by the list |

A spec with both, or with neither and no capability filter, is refused at
validation. Raising `host_count` from 5 to 6 when a host joins is the whole
operator action. No runner configuration is edited by hand.

**Resource profiles are measured, not assumed.** Each role carries a
`FleetJobProfile` (`CPUCores`, `MemoryBytes`, `pkg/orchestration/fleet_admission.go`)
that admission divides a host's measured room by. A spec's `profile` is the
role's. A spec without one uses the fleet's profile, which starts as
`DefaultFleetJobProfile` (1 core and 2 GiB) and which
`FleetAdmission.Recalibrate` replaces with what the fleet measured. Under this
design a role's profile is also recalibrated from the role's own run samples;
that is not built. The POC's measured starting points (handbook
`software/docs/20-sdlc-automation-reference.md` §8 cost models) are about
0.02 core and 3.4 GiB for an agent session and 3 to 4 cores for a CI run. A
role with no samples yet uses its seed profile and says so in the drift
report. It is never treated as free.

**Admission sees every host before it assigns.** This was the POC's largest
gap: the forge gives work to whichever runner polls first, and a busy runner
cannot hand it on. Here the decision is the scheduler's. It reads every live
host's facts, status and allocation in one snapshot (the placement engine's
[decision](../scheduler/architecture.md#decision)), filters by the spec and
by `FleetAdmission`, and commits to the host with the most measured room in
one go-qrdb transaction. A host is never offered work that another host has
room for.

## Credential custody

An agent host needs per-host AI-account credentials with strict refresh
rotation: one refresh lineage per host, renewed by a human login about once a
month. Placement owns this, because a host that cannot hold
the credential cannot carry the role, however much room it has.

- The login is a go-xkms OIDC credential (go-xkms row `oidc-credentials`), one
  for each account and host, reached through `sdk/go`. go-xkms alone redeems
  the refresh token; the host gets the current access token. It is not copied
  over SSH or tracked on a calendar. go-quicbaas keeps no credential store of
  its own for it (SPEC [Boundaries](../SPEC.md#boundaries)).
- The access token reaches the one host it is for (go-xkms row
  `oidc-credential-release`, planned): the host's node certificate is the only
  listed principal, and where the tenant requires attestation the token is
  sealed to a key the host's evidence binds.
- What a go-quicbaas unit may read of a tenant's credentials is stated by row
  `system-units`. Placement gives no unit a right.
- Adding an agent host is a declaration plus at most one human consent step:
  the login that starts the host's lineage, raised as a
  `PlacementConsentRequest` like any custody move.
- **Until the custody seam lands, the actuator moves only the fungible roles
  (ci, review).** A spec for the `agent` role is accepted and reported in the
  drift report, but it is never actuated. Actuating it without custody would
  misrepresent the knob: the count would say six agent hosts while only the
  hand-provisioned ones could run agents.

## Drift report

`ReportDrift(tenant, spec)` compares three inputs:

1. the spec (its hosts and required capabilities);
2. the inventory: registry records grouped by host, with the **union** of their
   capabilities (union answers "can anything on this host do X", which is all a
   host-level constraint can ask; picking one agent stays with
   `matchFleetNodeForTask`);
3. the live work of the spec's class: on main, `SessionRecord` (tenant, session
   id, `HostAffinity`), which replaces the archive's `WorkLease`.

A session record keeps the role its session was spawned with
(`SessionRecord.Role`). The adapter (`SessionWorkSource`) maps a record to a
placement role through the caller's `SessionRoleFunc`.

The server classifies a remote session spawned as a reviewer as `review` work,
any other remote session as `agent` work, and a local one (`BackendLocal`) as
no role. A record written before sessions kept their role reads as `agent`,
the class that never moves without consent. A remote session with no recorded
host keeps its role, so the report refuses it as unnameable rather than
dropping it. The server's source observes `agent` and `review`: a drift report
for a role no session records (`ci`) is refused
(`PlacementRoleUnobservedError`, precondition failed).

Findings come from one closed set of kinds: `host_not_admitted`,
`capability_missing`, `host_unregistered`, `spec_host_absent`,
`no_admissible_host`, `host_count_short` (fewer admissible hosts than
`host_count`), `host_count_exceeded` (the role's work runs on more hosts
than `host_count`), `host_count_underfilled` (enough admissible hosts, but
the role's work runs on fewer of them than `host_count`) and
`role_unclassified`. The archive's `node_unrecorded` is
gone: work with no recorded host is refused (below), not reported. Each
finding carries a remedy (`relocate` with its admissible destinations,
`no_candidate`, `operator_decision`) and the spec's disposition.

**Why exhaustive.** The report is what an operator trusts *instead of*
looking. A silent omission reads as "no drift". So exhaustiveness is checked
at construction, not by review. Every `PlacementSpec` field is classified as
constrained (it has a constraint function) or as deliberately not a
constraint. An unclassified, unknown or doubly-classified field fails
construction (`PlacementFieldUnclassifiedError`, `…UnknownError`,
`…AmbiguousError`). Adding a field to the spec without deciding what drift it
causes then fails the build's tests, rather than producing a report that
never mentions it.

**Refusal rules.** The report refuses to answer rather than answer wrongly:

- **A duplicate host description is refused** (`PlacementInventoryAmbiguousError`).
  If two inventory entries describe one host, keeping the last picks a
  capability set at random, union over-credits and intersection
  under-credits. Grouping records by host happens in the adapter, before the
  reporter sees them, so an ordinary multi-daemon host never trips this. Only
  a broken adapter does.
- **Unnameable work is refused** (`PlacementWorkUnnameableError`, naming the
  work and the field). Two pieces of work the report cannot tell apart would produce
  one finding that an actuator could apply to the wrong one. In the archive
  this was a lease with no tenant. On main a `SessionRecord` carries its
  tenant, so the rule becomes: work with no tenant, no id or no recorded host
  is refused with the work named, as is an id seen twice.
- **A live session record under the tenant whose body names no tenant or
  another tenant is refused as unnameable** (field `tenant_id`), not skipped:
  the report reads the tenant's records as stored, without the session list's
  tenant filter.
- A spec whose role is not in the classification table reports
  `role_unclassified` and is never actuated.
- An edit written against a stale generation is refused
  (`PlacementSpecStaleError`), not merged.

## Actuation

The actuator consumes a drift report. It does not re-derive one. Each spec
resolves to one disposition: `forbidden` (`actuate` false), `automatic`,
`needs_consent` or `unclassified` (refuses). The disposition comes from a
single table of classes:

| Class | Disposition | Why |
|---|---|---|
| fungible: CI and review runs, sandboxed job sessions | `automatic` | Fully described by their inputs. Losing one costs a re-run |
| custody: persistent agent sessions | `needs_consent` | Holds a forge token, a signing key, a session and in-flight work. Moving it moves custody |

The table in the code holds three roles today: `ci` and `review` are
`automatic`, `agent` is `needs_consent`. Any other role, a sandboxed job
session's included, is `unclassified`.

**The sweep honours `actuate`.** A spec declared without it is never
actuated, whatever disposition its drift source gives the report: the sweep
records its drift as report-only (`report_only`) and does not call the
actuator.

**Fungible moves are automatic.** The actuator checks the destination with
`FleetAdmission.Admit` and orders the move through the `Relocator` port. It
tries only the finding's first destination, the only one admission-checked:
a refused first destination is recorded as `admission_refused` and no other
destination is tried.

**Every other move needs per-move consent.** The actuator raises a
`PlacementConsentRequest` and stops. A request is identified by a hash of the
move: tenant, spec name, **spec generation**, class, work id and source host,
each length-prefixed so distinct moves cannot collide. So two control-plane
replicas raise the same request without coordinating, and editing the spec
voids outstanding grants. The request is created once with a guarded create
(`PutIfAbsent`), and the answer is swapped onto it. A later sweep that loses
the create reads the existing answer instead of overwriting it. States are
`pending`, `granted`, `refused` and `incoherent`. An unreadable ledger fails the
actuation. It never defaults to permission.

**The mover/decider decision is recorded.** The actuator, which decides,
writes an `ActuationRecord` for every move it orders, fungible and consented
alike, failures included. The `Relocator`, which only moves things, is not
trusted to write that record. The record id includes the outcome, so a move
that failed and then succeeded leaves two records, while repeats of one result
collapse. Two artifacts, two facts: the consent request says a person agreed,
and the actuation record says the system acted.

## Mapping table

Archive tips: `db4af910` (wp13) and `9e3b13d2` (wp14). Only the placement
commits are mapped. The ancestors the two branches share are out of scope for #761.

| Commit | Subject | Verdict | Target and reason |
|---|---|---|---|
| e43129fe | declarative placement surface, lost-edit refusal | **adapt** | `PlacementSpec` and `PlacementDeclarer` become a tenant-scoped spec store in the orchestration service over the injected KV (`CompareAndSwap`), keyed per tenant like `orch/agent/{tenantID}/…`. `CoordinationStore` and `WorkloadClassProfile` do not exist on main |
| 0e10a6f1 | drift report, exhaustive by construction | **adapt** | `DriftReporter` and the field-coverage check are kept. Inputs move from `WorkLease`/`CoordinationStore` to `SessionRecord` and the fleet inventory adapter |
| da700901 | duplicate node description refused | **take as-is** | The rule and `PlacementInventoryAmbiguousError` carry over unchanged, keyed on host |
| db4af910 | unnameable work refused | **adapt** | The refusal stays. Its subject changes from a tenantless `WorkLease` to a `SessionRecord` missing a tenant, id or host |
| 089b6684 | wp13 copied verbatim into wp14 | **drop** | Duplicates e43129fe–db4af910 byte for byte (its own digests say so) |
| d40b48d1 | registry lists agents, placement places on hosts | **adapt** | `FleetInventory` over `FleetRegistry.ListFleetNodes` / `FleetNode` (was `AgentRegistration` / `ListAgents`), grouping by `FleetNode.Host` and taking the union of capabilities |
| 82a25280 | per-move consent | **adapt** | `ConsentLedger` and `ConsentMove.RequestID` are kept. They use the injected KV's `PutIfAbsent`/`CompareAndSwap` instead of `CoordinationTransactor`. `ConsentAnswer.By` comes from the authenticated subject, not the request body |
| 407f2d83 | fungible-move actuation | **adapt** | `Actuator` is kept, plus a destination check through `FleetAdmission.Admit`. The `Relocator` is implemented by the orchestration service as a re-spawn with strict host affinity |
| 0bdacdb9 | mover/decider split, actuation record | **take as-is** (rule) / **adapt** (store) | The decider writes `ActuationRecord` itself and the outcome is in the id. Ledger storage moves to the injected KV |
| d83c134a | lease names its tenant on the value (not named in the brief) | **drop** | Superseded: `SessionRecord` already carries `TenantID` |
| 3f7eb214 | RequiredCapabilities constrains every entry | **adapt** (re-apply) | **Landed (P0).** `matchFleetNodeForTask` now hard-matches every entry through `filterFleetNodesByCapabilities` before backend, host-affinity and default selection, and refuses with `NoMatchingFleetNodeError` (constraint `capability`); `persistent_sessions` stays backend-scoped |
| 9e3b13d2 | doc comment: the gate the union rests on | **adapt** | The comment moves with the inventory adapter and names `matchFleetNodeForTask` once that fix (above) is real |

## Interfaces

Service layer (`pkg/service`, over orchestration). Transports call only this:

```go
type FleetPlacementService interface {
    DeclarePlacementSpec(ctx context.Context, tenantID string, spec *orchestration.PlacementSpec) (*orchestration.PlacementSpec, error)
    GetPlacementSpec(ctx context.Context, tenantID, name string) (*orchestration.PlacementSpec, error)
    ListPlacementSpecs(ctx context.Context, tenantID string) ([]*orchestration.PlacementSpec, error)
    WithdrawPlacementSpec(ctx context.Context, tenantID, name string) error
    GetPlacementDrift(ctx context.Context, tenantID, name string) (*orchestration.DriftReport, error)
    ListConsentRequests(ctx context.Context, tenantID string, state orchestration.ConsentState) ([]*orchestration.PlacementConsentRequest, error)
    AnswerConsent(ctx context.Context, tenantID, requestID string, answer orchestration.ConsentAnswer) (*orchestration.PlacementConsentRequest, error)
    // An empty spec lists the records of every spec.
    ListActuations(ctx context.Context, tenantID, spec string) ([]*orchestration.ActuationRecord, error)
    // The same records, one page at a time.
    ListActuationsPage(ctx context.Context, tenantID, spec string, page *orchestration.Page) (*orchestration.PageResult[*orchestration.ActuationRecord], error)
}
```

Ports the core depends on: `PlacementInventory` (implemented over
`FleetRegistry`), `Relocator` (orchestration re-spawn), and a destination
admission check (`FleetAdmission`).

**Authorization is go-qrdb's only.** Each verb maps to a permission
contributed through `pkg/permission` (`qrdbsdk.RegisterPermissions` and its
role and duty registrations). The PEP decides. The service adds no role
checks of its own. The permissions are `placement:read` (get, list, drift,
consent requests, actuations), `placement:manage` (declare, withdraw) and
`placement:consent` (answer). The tenant is the subject's OU. `tenant_id` must match it unless
the system-tenant rule applies, as for every fleet verb. `ConsentAnswer.By`
is the subject. A request body cannot name the decider.

**SDK.** New methods on the orchestrator client (`sdk/go/client/orchestrator`,
beside `ListFleetNodes`): `DeclareFleetPlacementSpec`,
`GetFleetPlacementSpec`, `ListFleetPlacementSpecs`,
`WithdrawFleetPlacementSpec`, `GetFleetPlacementDrift`,
`ListFleetPlacementConsents`, `AnswerFleetPlacementConsent`,
`ListFleetPlacementActuations`.

**Transports.** Every verb reaches REST, gRPC, QUIC, MCP and Unix, plus the
embedded transport, and the CLI (`quicbaas fleet placement …`). A transport
returning `not yet supported by SDK` blocks the slice. The actuator sweep
itself has no verb: it is a server-side reconciler.

## Slices

Each slice is one lane (≤ ~150 turns), lands green and leaves main shippable.

| # | Slice | Tests and verification |
|---|---|---|
| P0 | **Landed.** Re-apply 3f7eb214: every `RequiredCapabilities` entry is a hard match in `matchFleetNodeForTask` (`persistent_sessions` stays backend-scoped) | Table test per capability. A regression test that a `docker` requirement no longer dispatches to an agent without it. `make test-orchestration` |
| P1 | **Landed** (`placement.go`, `placement_store.go`, `placement_inventory.go`; the lost-edit test runs on `NewMemoryTaskKV`'s guarded writes). `PlacementSpec` with `role` and `host_count` or `hosts`, a per-role `FleetJobProfile`, validation, tenant-scoped store with CAS generation, `FleetInventory` grouping by host, the refusal error types | Lost-edit test (two racing declares, one `PlacementSpecStaleError`), using `pkg/testutil/qrdbnode` under the consensus-arbitration carve-out. A control test feeding the same records through a one-for-one inventory (refused) and through the adapter (reported). `make test-orchestration` |
| P2 | **Landed** (`placement_drift.go`). Read-only `DriftReporter` over specs, the inventory and `SessionRecord`, the field-coverage check, the unnameable-work refusal | One test per finding kind. Mutation checks that an unclassified field fails construction. Duplicate-host and tenantless-session refusals. `make test-orchestration` |
| P3a | **Landed.** `FleetPlacementService` (declare/get/list/withdraw/drift), `placement:read`/`manage` contributions, REST + gRPC + embedded + SDK client | Service tests with error paths. Authz table tests (denied without the permission, cross-tenant refused). `make test-service`, `test-api-rest`, `test-api-grpc` and the SDK client's package target |
| P3b | **Landed.** The same verbs on QUIC, MCP, Unix and the CLI. Docs in `api.md` / `cli.md` | Per-transport handler tests. Parity test across transports. A new `integration-test-fleet-placement` E2E over every transport (CI runs it, since it needs Docker) |
| P4 | **Landed.** `ConsentLedger` (raise/answer/get), `placement:consent`, list/answer verbs on all transports | Guarded-create race (one request, answer survives a re-raise). Generation change voids a grant. Unreadable ledger refuses. `By` taken from the subject |
| P5 | **Core landed** (`placement_actuation.go`: the guarded `ActuationLedger`, one record per ordered move and outcome; `placement_actuator.go`: the `PlacementActuator` over a drift report with the `Relocator` and `PlacementAdmission` ports; a move that needs consent raises a request and is never relocated, even when granted, until open question 8 lands). **Wiring core landed**: `placement_admission.go`, the `FleetPlacementAdmission` adapter that admits a destination when one of the tenant's registered nodes on it passes `FleetAdmission` at that node's live load, matching the node by host identity without its port (a registry error, an unknown host or another tenant's node is a refusal); `placement_sweep.go`, the `PlacementSweep` that, on the scheduler leader only, runs drift then `Actuate` over one tenant's specs declared with `actuate` (the drift of any other spec is recorded report-only), skipping unobserved roles and collecting per-spec errors while the rest run. Owner ruling R15 settled open questions 3 and 6 and the custody question: agent placement stays report-only until per-host custody exists, close and re-spawn happen only between turns, and the scheduler leader runs the sweep. **Ledger read landed**: `ListFleetPlacementActuations` (`placement:read`, optional `spec`) on REST (`GET /api/v1/fleet/placement-actuations`), gRPC, MCP (`quicbaas_fleet_placement_actuation_list`), QUIC, Unix, embedded, the SDK and the CLI (`quicbaas fleet placement actuations [spec]`). **Hosting landed**: `placement_relocation.go`, the `OrderRelocator` whose durable order the review job itself takes before its first prompt; `job_run_relocation.go`, the close and strict-affinity re-spawn with its fallback to the origin; `pkg/server/fleet_placement_sweep.go`, the sweep over every tenant on the scheduler leader. A move of an `agent` session waits for open question 8. | Disposition partition tests (unknown refuses). Fail-then-succeed leaves two records. An admission refusal is recorded, not moved. A move without a grant never calls the `Relocator` |

## Attested capabilities

A required capability may name an attested attribute of the host: its
platform class, processor generation or TCB level. go-xkms's Verifier writes
these from the host's appraised evidence, and placement reads them with the
attestation result. A capability a host states about itself at registration
never satisfies an attested requirement, and a host whose result is no longer
affirming stops matching it.

## Open questions

For the owner or the CA. None is decided here.

1. **Home package and SPEC row.** Does placement live in `pkg/orchestration`
   (beside the registry and admission, as this note assumes) or under the
   scheduler, where SPEC's `declarative-placement` row and ROADMAP #28 point?
   Which row does #761 trace to? **Answered**:
   workload placement is go-quicbaas's own scheduler. The row is
   `declarative-placement`, and #761 and #28 trace to it. The decision runs on
   the scheduler's placement engine (`pkg/scheduler/placement`). The spec
   store, drift report and actuator sit beside the fleet registry and
   admission they read.
8. **The custody seam's provider row.** Which go-xkms row holds per-host
   AI-account credential custody with refresh rotation? **Answered**:
   `oidc-credentials` holds and refreshes the login, and
   `oidc-credential-release` gives its access token to the one host. Until the
   second is pinned, the `agent` role is reported, not actuated
   ([Credential custody](#credential-custody), [plan 1681](../plans/1681.md)).
2. **Workload classes on main.** The archive classified `ci`, `review` and
   `agent` on a `WorkLease`. Main has no workload class on `SessionRecord`.
   What are the classes, and where is a session's class recorded?
   **Partly answered**: `SessionRecord.Role` records the spawn's role, which
   separates `review` from `agent`. **Answered** for `ci`: a run is recorded
   once, by the session whose container runs the project's verification
   commands and takes no turn. The record names its job and its host. A run on
   a forge's own runner is not recorded. Planned:
   [plan 1681](../plans/1681.md), slice `ci-class-on-the-session`.
3. **Relocating a custody session.** Is "close, then re-spawn with strict
   affinity" an acceptable move for a persistent agent session, or does a
   consented move need workspace and session hand-off (like the account
   rotation's resume)? This may need its own design. **Answered**: close and
   re-spawn, and only between turns.
4. **Tenant scope of hosts.** Registry records are per tenant. Is a spec
   per tenant, with hosts shared across tenants, or system-scoped? This
   decides whether the inventory sweeps one tenant or all of them. **As
   built**: a spec is per tenant, sees that tenant's registry records only, and
   the sweep visits every tenant.
5. **Permissions.** Are `placement:read`/`write`/`consent` the right names?
   Which built-in roles hold them? Which duty does `placement:consent` belong
   to (governance, or undeclared)? **Answered**: the permissions
   are `placement:read`, `placement:place`, `placement:manage` and
   `placement:consent` (`pkg/permission`). The built-in Admin holds all four and
   the Operator the first two. All are outside the Security Officer's duties.
6. **Who hosts the actuator sweep**, at what interval, and is it
   leader-elected (scheduler leader) or run by every control-plane replica
   (which the derived request ids would tolerate)? **Answered**: the server
   hosts it and the scheduler leader runs it, by default every 30 seconds.
7. **Issue note correction.** The issue says 3f7eb214 is already reflected in
   `control_loop.go`. It is not (see the mapping). Confirm that P0 goes ahead
   as a prerequisite. **Answered:** P0 went ahead first and has landed.

## See also

[architecture.md](architecture.md) · [api.md](api.md) ·
[orchestration](../orchestration/architecture.md) ·
[scheduler](../scheduler/architecture.md) ·
[authorization](../authorization/api.md#permissions-go-quicbaas-contributes-to-go-qrdb)
