# Agent Fleet — API Reference

> **Status: NORMATIVE** · Last verified: 2026-12-23

The tenant is always passed as the query parameter `?tenant_id=`; there is no
tenant header. Responses are JSON.

## Capabilities and transports

QUIC serves the REST routes and the Unix socket serves the gRPC services.
Embedded calls the Go SDK client in process: `client.Orchestrator()`, except
where the row names another.

| Capability | REST and QUIC | gRPC and Unix | MCP | Embedded |
|---|---|---|---|---|
| Register a node | `POST /api/v1/fleet` | `RegisterFleetNode` | `quicbaas_fleet_register` | `RegisterFleetNode` |
| List nodes | `GET /api/v1/fleet` | `ListFleetNodes` | `quicbaas_fleet_list` | `ListFleetNodes` |
| Get a node | `GET /api/v1/fleet/{nodeID}` | `GetFleetNode` | `quicbaas_fleet_status` | `GetFleetNode` |
| Remove a node | `DELETE /api/v1/fleet/{nodeID}` | `RemoveFleetNode` | `quicbaas_fleet_remove` | `RemoveFleetNode` |
| Heartbeat | `POST .../{nodeID}/heartbeat` | `FleetNodeHeartbeat` | `quicbaas_fleet_heartbeat` | `FleetNodeHeartbeat` |
| Disable or enable a node | `POST .../{nodeID}/disable`, `.../enable` | `MISSING` | `quicbaas_fleet_disable`, `quicbaas_fleet_enable` | `DisableFleetNode`, `EnableFleetNode` |
| Models a node's backend serves | `GET .../backends/{backendName}/models` | `ListBackendModels` | `quicbaas_orchestrator_list_backend_models` | `ListBackendModels` |
| Enroll with a certificate | `POST /api/v1/fleet/enroll` | `MISSING` | `MISSING` | `MISSING` |
| Placement specs, drift, consents, actuations | [Placement specs](#placement-specs) | `DeclareFleetPlacementSpec` and the rest of [gRPC](#grpc) | `quicbaas_fleet_placement_*` | the gRPC names |
| Worker image | [routes](engineering.md#on-demand) | `SDLCService` | `quicbaas_sdlc_worker_image*` | `client.SDLC()` |

## REST

| Method and path | Permission | Handler |
|---|---|---|
| `GET /api/v1/fleet` | `orchestrator:status` | `HandleListFleetNodes` |
| `POST /api/v1/fleet` | `orchestrator:agent_register` | register a node |
| `GET /api/v1/fleet/{nodeID}` | `orchestrator:status` | get a node |
| `DELETE /api/v1/fleet/{nodeID}` | `orchestrator:close` | remove a node |
| `GET /api/v1/fleet/{nodeID}/backends/{backendName}/models` | `orchestrator:backend_list` | models a backend serves |
| `POST /api/v1/fleet/{nodeID}/disable` | `orchestrator:agent_remove` | disable and revoke credentials |
| `POST /api/v1/fleet/{nodeID}/enable` | `orchestrator:agent_register` | re-enable |
| `POST /api/v1/fleet/{nodeID}/heartbeat` | `orchestrator:agent_heartbeat` | `HandleFleetNodeHeartbeat` |
| `POST /api/v1/fleet/enroll` | mTLS client certificate | `HandleFleetEnroll` |
| `GET /api/v1/fleet/placements` | `placement:read` | list placement specs |
| `GET /api/v1/fleet/placements/{name}` | `placement:read` | get a placement spec |
| `PUT /api/v1/fleet/placements/{name}` | `placement:manage` | declare a placement spec |
| `DELETE /api/v1/fleet/placements/{name}` | `placement:manage` | withdraw a placement spec |
| `GET /api/v1/fleet/placements/{name}/drift` | `placement:read` | the spec's drift report |
| `GET /api/v1/fleet/placement-consents` | `placement:read` | list per-move consent requests (`tenant_id`, `state`) |
| `POST /api/v1/fleet/placement-consents/{id}/answer` | `placement:consent` | grant or refuse a pending consent request |
| `GET /api/v1/fleet/placement-actuations` | `placement:read` | list the actuation ledger (`tenant_id`, `spec`, `limit`, `offset`, `sort`, `q`) |
| `POST /api/v1/fleet/declared-nodes` | `orchestrator:agent_register` | declare a fleet node and reserve its names (`name`, `dns_names`; `tenant_id` in the query); 201 ([Declaring a node](user.md#declaring-a-node)) |
| `GET /api/v1/fleet/declared-nodes` | `orchestrator:status` | list the declared nodes (`tenant_id`, `name`) |
| `GET /api/v1/fleet/declared-nodes/{id}` | `orchestrator:status` | get one declaration |
| `DELETE /api/v1/fleet/declared-nodes/{id}` | `orchestrator:agent_remove` | delete a declaration and free its names; 204 |

### List

`GET /api/v1/fleet?tenant_id=acme` filters on `host`, `node_type`, `backend`
(membership in the served backends) and `status`, plus the standard paging
parameters. The response is an envelope:

```json
{ "nodes": [ ... ], "count": 2, "total": 7 }
```

`count` is the number of records in this response; `total` is the number
matching the filter.

### Register

`POST /api/v1/fleet?tenant_id=acme`, body `RegisterFleetNodeRequest`:
`tenant_id`, `name`, `host`, `backend`, `model`, `node_type`, `capabilities`,
`work_dir`, `metadata`. `name`, `host` and `node_type` are required, and a
`tenant_id` in the body wins over the query's. The response is `201 Created`
with the node record under `node`.

### Node status

`registered`, `running`, `idle`, `offline`, `error`, `disabled`.

### Disable and enable

Both need `?tenant_id=` (400 without). Disable marks the node `disabled` and
revokes its OAuth2 client and certificate pin; disabling a disabled node
answers 409 (`FleetNodeAlreadyDisabledError`), enabling a node that is not
disabled answers 409 (`FleetNodeNotDisabledError`), and an unknown node
answers 404. There is no gRPC RPC and no CLI verb.

### Heartbeat

`POST /api/v1/fleet/{nodeID}/heartbeat?tenant_id=acme`. The body is optional:
an empty body is a valid bare heartbeat (cap 64 KiB), and a malformed one
answers 400. The server reads `bind_addr`, `sandbox_policy`,
`has_container_runtime`, the served `backends`, `max_concurrent_jobs`,
`signing_agents`, `signing_relay`, `images`, `host_metrics`
([user.md](user.md#host-metrics-and-fleet-health)) and `devices` (NVIDIA GPU,
Intel NPU, RAPL package power), and ignores any other field. Served backends
let the record be corrected after registration.

An agent that has a unit supervisor also sends the state of its units:

| Field | Content |
|---|---|
| `units` | One report per unit: `unit`, `class`, `state` (`stopped`, `starting`, `running`, `backoff`, `exhausted` or `failed`), `restarts` (launches the supervisor made again by itself), `last_exit` (`pid`, `cause`, `at`) and `exit_hook_error`. An empty `class` or `exit_hook_error`, an empty `cause` (the unit was asked to stop) and the `last_exit` of a unit that has never ended are left out |
| `units_total` | How many units the agent supervises, counted before `units` is cut |

Both are absent when the agent supervises no units; one whose supervisor was
given an empty list of units sends `[]` and 0. `units` takes at most
24 KiB: the `exhausted` and `failed` units come first, then the others, each
group by name, and the array ends before the first report that does not fit.
`units_total` is then larger than the length of `units`. The supervisor cuts
`cause` and `exit_hook_error` at 256 bytes each. The control plane accepts
both fields but does not store or show them yet, and `quicbaas fleet serve`
supervises no units yet, so it sends neither.

Response:

```json
{ "node_id": "agent-acme-agent-node-01", "heartbeat": true }
```

An unknown node with a valid peer certificate is re-published and accepted
rather than answered 404 ([architecture.md](architecture.md#liveness-heartbeat-and-recovery)).

### Enrollment

`POST /api/v1/fleet/enroll` is authenticated by the mTLS client certificate,
not a token. The body is at most 64 KiB: `tenant_id`, `bind_addr`,
`advertise_addr`, `sandbox_policy`, `hostname` and `metadata`. The tenant is
the certificate's subject `OU`, and the body's `tenant_id` must equal it.

| Status | Error | Cause |
|---|---|---|
| 201 | | Enrolled |
| 400 | `invalid_request` | Malformed or oversized body, no `tenant_id`, or a certificate identity IAM does not accept |
| 401 | `invalid_client` | No client certificate, or one without the ClientAuth and ServerAuth EKUs, without its own CN as a verified name, or without a tenant in the `OU` |
| 403 | `tenant_mismatch` | The body's tenant differs from the certificate's `OU`, or the tenant SPIFFE SAN is missing or names another tenant |
| 403 | `agent_disabled` | An administrator disabled the node |
| 409 | `agent_id_conflict` | The node ID is held by another identity |
| 409 | `agent_name_conflict` | The certificate names the control plane, or a name another node of the tenant holds |
| 422 | `agent_address_unreachable`, `agent_address_loopback_in_cluster` | The control plane cannot dial the address ([user.md](user.md#the-address-the-control-plane-dials)) |
| 500 | `server_error` | The identity or its grant could not be stored |
| 503 | `server_error`, `temporarily_unavailable` | `server_error`: the names could not be reserved. `temporarily_unavailable`, with `Retry-After: 5`: another enrollment of the node is in progress, its current credentials could not be read, or the node could not be recorded |

Response fields: `client_id`, `client_secret` (plaintext, returned only
here), `agent_id`, `service_account_id`, `role`, `scopes`, `event_ingest_addr`
(the gRPC ingest URL, not the REST port) and `mtls_client_id`. Enrollment is
idempotent per tenant + CN: the `client_id` is stable and the secret rotates.

Granted scopes: `agent:runtime:spawn`, `agent:runtime:prompt`,
`agent:runtime:status`, `orchestrator:agent_heartbeat`, `orchestrator:hook`,
`agent_accounts:materialize`, `agent_accounts:read`, `agent_accounts:list`.
Token endpoints are `/oauth2/token` and `/oauth2/token-mtls`.

### Placement specs

A placement spec says where a role's work may run across the fleet's hosts
([rules](architecture.md#placement-drift-and-actuation)). `tenant_id` is
optional on these routes: empty is the caller's tenant, and naming another is
403. The static `placements` segment shadows a node whose ID is literally
`placements`; node IDs are generated, so none is.

`PUT /api/v1/fleet/placements/{name}` takes the spec: `role`, either
`host_count` or `hosts` (never both), `profile`, `required_capabilities`,
`actuate` and `generation`. The body's `name`, if given, must be the path's.
`generation` is the one the caller read, or 0 to create. The response is the
stored spec at its new generation.

`GET .../{name}/drift` is the read-only report of the role's work against the
hosts the spec admits: `observed_work`, `admissible_hosts` and `findings`,
each with a `kind`, the `host` and `work_id` it is about, and a `remedy`.
Drift is reported and never acted on here. `actuate` is stored for the
placement sweep, which actuates only specs declared with it and records the
drift of every other spec as report-only. The scheduler leader
runs the sweep, so no route moves work itself
([The sweep](architecture.md#the-sweep-and-the-move)).

`DELETE` answers `{ "name": "agents", "withdrawn": true }` and the list
answers `{ "specs": [ ... ], "count": 1 }`.

| Status | Cause |
|---|---|
| 400 | Invalid spec, or the body's name is not the path's |
| 403 | Another tenant named |
| 404 | No such spec |
| 409 | A create of an existing spec, or a stale `generation` |
| 412 | The drift report cannot be complete; the message names what to fix |
| 503 | The server has no fleet placement service |

Consent requests: an answer's body is
`{"state":"granted"|"refused","reason":"..."}` and carries no answerer field;
the answer is recorded as the authenticated subject's. The list answers
`{ "requests": [ ... ], "count": n }`. The answer route answers 400 for an
invalid state, 403 with no subject or for another tenant, 404 for no such
request, 409 for a request already answered, 412 for an incoherent request
and 503 when the server has no fleet placement service.

Actuation records: `GET /api/v1/fleet/placement-actuations` lists the
actuator's ledger, one record per move it ordered, refused at admission or
failed: `id`, `spec_name`, `spec_generation`, `role`, `work_id`, `from_host`,
`to_host`, `finding_kind`, `outcome` (`relocated`, `admission_refused`,
`failed`), `detail` and `ordered_at`. `spec` narrows it to one spec. The list
is paged like the other fleet lists (`limit` default 25, capped at 100;
`offset`; `sort` `id` or `ordered_at`, either with `:desc`; `q`) and answers
`{ "actuations": [ ... ], "count": n, "total": t, "limit": l, "offset": o,
"next_offset": k }`. `detail` holds only a tenant-safe reason (the
destination's refusal reasons, or "relocation failed"; never the raw error).
It answers 400 for a bad paging parameter or unknown sort field, 403 for
another tenant and 503 when the server has no fleet placement service or no
ledger is bound.

### Worker image

`GET /api/v1/sdlc/worker-image` and `POST /api/v1/sdlc/worker-image/refresh`;
see [The worker image refresh](engineering.md#the-worker-image-refresh).

## MCP

| Tool | Permission |
|---|---|
| `quicbaas_fleet_register` | `orchestrator:agent_register` |
| `quicbaas_fleet_list` | `orchestrator:agent_list` |
| `quicbaas_fleet_status` | `orchestrator:agent_read` |
| `quicbaas_fleet_remove` | `orchestrator:agent_remove` |
| `quicbaas_fleet_heartbeat` | `orchestrator:agent_heartbeat` |
| `quicbaas_fleet_disable` | `orchestrator:agent_remove` |
| `quicbaas_fleet_enable` | `orchestrator:agent_register` |
| `project_grant_fleet_node` | `project:grant` |
| `project_revoke_fleet_node` | `project:revoke` |
| `quicbaas_fleet_placement_declare` | `placement:manage` |
| `quicbaas_fleet_placement_get`, `quicbaas_fleet_placement_list` | `placement:read` |
| `quicbaas_fleet_placement_withdraw` | `placement:manage` |
| `quicbaas_fleet_placement_drift` | `placement:read` |
| `quicbaas_fleet_placement_consent_list` | `placement:read` |
| `quicbaas_fleet_placement_consent_answer` | `placement:consent` |
| `quicbaas_fleet_placement_actuation_list` | `placement:read` |
| `quicbaas_fleet_node_declare` | `orchestrator:agent_register` |
| `quicbaas_fleet_node_declaration_get` | `orchestrator:status` |
| `quicbaas_fleet_node_declaration_list` | `orchestrator:status` |
| `quicbaas_fleet_node_declaration_delete` | `orchestrator:agent_remove` |

The declaration tools take `tenant_id` (optional) and answer in the REST
routes' JSON. Declare takes `name` and `dns_names`, get and delete `id`, and
list an optional `name`. Delete answers `{"id": ..., "deleted": true}`.

The placement tools other than declare take `tenant_id` (optional, as on
REST) and `name`. Declare takes `tenant_id` and `spec`, the REST body, which
names the spec; a top-level `name`, when given, overrides `spec.name`. The
consent list takes `tenant_id` and `state`, and the answer `tenant_id`, `id`,
`state` and `reason`. The actuation list takes `tenant_id`, `spec`, `limit`,
`offset`, `sort` and `q`. Their results are the REST responses.

`quicbaas_fleet_list` takes the same `status`, `backend` (membership), `host`
and `node_type` filters as `GET /api/v1/fleet`, paged per
[List paging](../orchestration/api.md#list-paging-sorting-and-search).

## gRPC

`OrchestratorService` (`api/proto/orchestrator.proto`): `RegisterFleetNode`,
`GetFleetNode`, `ListFleetNodes`, `RemoveFleetNode`, `FleetNodeHeartbeat`,
`ListBackendModels`, and `PushEvents` (the node's event stream), plus the
placement specs: `DeclareFleetPlacementSpec`, `GetFleetPlacementSpec`,
`ListFleetPlacementSpecs`, `WithdrawFleetPlacementSpec`,
`GetFleetPlacementDrift`, `ListFleetPlacementConsents`,
`AnswerFleetPlacementConsent` and `ListFleetPlacementActuations`, with the
REST routes' permissions. A stale generation and a second answer are
`ALREADY_EXISTS`, an incomplete report `FAILED_PRECONDITION`, and a server
without the service `UNAVAILABLE`. `ProjectService`
(`api/proto/project.proto`): `GrantFleetNodeRole`, `RevokeFleetNodeRole`.
Declared nodes are not served over gRPC yet.

The node's own service, `quicbaas.fleet.runtime.v1.FleetRuntime`
(`api/proto/fleet_runtime.proto`), is served on `--bind` and called by the
control plane: `Enroll`, `Spawn`, `ResumeSession`, `Prompt`, `Status`, `Close`,
`Heartbeat` (bidirectional stream), `Infer` (server stream), `ListModels`,
`ExecSession`, `RemoveWorkspace`, `SigningRelay` and the unit verbs
`StartUnit`, `StopUnit`, `RestartUnit` and `ListUnits`. `ResumeSession` starts a
new process for a session a restart of the node took, with the permission and
the checks of `Spawn`. With `check_only` it starts nothing and says whether it
could: `ALREADY_EXISTS` when the node runs the session, the reason in
`unsupported` when it cannot resume it, and an empty answer when it can.

`PushEvents` ends with `PERMISSION_DENIED` when a node reports a session as lost
that is not bound to it. The status detail `SessionFaultEvidence` names the
session, and the node sends its other reports on a new stream.

### Unit verbs

They act on the units the agent supervises.

| RPC | Request | Answer | Scope |
|---|---|---|---|
| `StartUnit` | `tenant_id`, `unit` | The unit's report, once the unit is ready | `agent:runtime:spawn` |
| `StopUnit` | `tenant_id`, `unit` | The unit's report, once nothing of the unit runs | `agent:runtime:spawn` |
| `RestartUnit` | `tenant_id`, `unit` | The unit's report, once the unit is ready again | `agent:runtime:spawn` |
| `ListUnits` | `tenant_id` | `units`: every unit's report, sorted by name; empty when the agent supervises none | `agent:runtime:status` |

A report has the fields of the heartbeat's `units`. A verb acts on the named
unit alone: a unit it depends on is never started, and a dependent is never
stopped.

Like every call of this service, the verbs are admitted only over mutual TLS
from the control plane's node-link client certificate. The agent embedded in
the control plane's process is called in-process and needs none. The scope is
checked on the agent's own enrolled identity.

An acting verb goes on when its caller hangs up, and is audited either way. It
ends after 5 minutes at the latest.

| Status | Cause |
|---|---|
| `UNAUTHENTICATED` | The caller is not the control plane, or the agent has not completed enrollment |
| `PERMISSION_DENIED` | No `tenant_id`, another tenant than the agent's, or the agent's identity lacks the scope |
| `INVALID_ARGUMENT` | An acting verb names no `unit` |
| `NOT_FOUND` | The agent has no such unit |
| `FAILED_PRECONDITION` | The agent supervises no units, a dependency is not ready, the restart budget is spent, the units' dependencies form a cycle, or the supervisor has stopped |
| `UNAVAILABLE` | `StartUnit` or `RestartUnit` while the agent drains |
| `INTERNAL` | Any other failure, such as a teardown that failed or the 5 minutes running out |

Nothing calls these verbs yet, and `quicbaas fleet serve` supervises no units
yet: there an acting verb answers `FAILED_PRECONDITION` and `ListUnits` an
empty list. The `Heartbeat` stream's `HeartbeatBeat` has the fields `units`
and `units_total` too, but no sender fills them.

## See also

[cli.md](cli.md) · [engineering.md](engineering.md) · [user.md](user.md)
