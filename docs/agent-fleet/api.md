# Agent Fleet — API Reference

> **Status: NORMATIVE** · Last verified: 2026-11-14
> The fleet registry, enrollment, MCP and gRPC surfaces, checked against
> `pkg/api/rest/routes_*.go` and `api/proto`. Conflicts with this document are
> defects.

The tenant is always passed as the query parameter `?tenant_id=`; there is no
tenant header. Responses are JSON.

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
`work_dir`, `metadata`. `name`, `host` and `node_type` are required. The
response is `201 Created` with the node record.

### Node status

`registered`, `running`, `idle`, `offline`, `error`, `disabled`.

### Disable and enable

Both need `?tenant_id=` (400 without). Disable marks the node `disabled` and
revokes its OAuth2 client and certificate pin; disabling a disabled node
returns `FleetNodeAlreadyDisabledError`, and enabling a node that is not
disabled returns `FleetNodeNotDisabledError`. Disable and enable are on REST
and MCP only, with no CLI verb and no gRPC RPC.

### Heartbeat

`POST /api/v1/fleet/{nodeID}/heartbeat?tenant_id=acme`. The body is optional:
an empty body is a valid bare heartbeat (cap 64 KiB). When present it carries
`bind_addr`, `active_sessions`, `sandbox_policy`, the served `backends`, and
device telemetry (NVIDIA GPU, Intel NPU, RAPL package power). Served backends
let the record be corrected after registration. Response:

```json
{ "node_id": "agent-acme-agent-node-01", "heartbeat": true }
```

An unknown node with a valid peer certificate is re-published and accepted
rather than answered 404 ([architecture.md](architecture.md#liveness-heartbeat-and-recovery)).

### Enrollment

`POST /api/v1/fleet/enroll` is authenticated by the mTLS client certificate,
not a token. Body ≤ 64 KiB; `tenant_id` in the body must match the
certificate.

| Status | Error | Cause |
|---|---|---|
| 201 | | Enrolled |
| 400 | `invalid_request` | Malformed body |
| 401 | `invalid_client` | Certificate lacks OU `agents` or the ClientAuth EKU |
| 403 | `tenant_mismatch` | Body tenant differs from the certificate Organization or SPIFFE SAN |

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
(go-quicbaas#1681; design in [docs/scheduler/](../scheduler/)). `tenant_id` is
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
drift of every other spec as report-only. The sweep and its actuator are built
but the server does not run them yet, so no route moves work
([placement.md](placement.md), slice P5).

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
"next_offset": k }`, 400 for a bad paging parameter or unknown sort field,
`detail` holding only a tenant-safe reason (the destination's refusal reasons,
or "relocation failed"; never the raw error), 403 for another tenant and
503 when the server has no fleet placement service or no ledger is bound.
Until the server runs the sweep the ledger is empty.

### Worker image

`GET /api/v1/sdlc/worker-image` and `POST /api/v1/sdlc/worker-image/refresh`;
see [worker-image.md](worker-image.md).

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
| `project_grant_fleet_node`, `project_revoke_fleet_node` | project grants |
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
consent list takes `tenant_id`
and `state`, and the answer `tenant_id`, `id`, `state` and `reason`. The
actuation list takes `tenant_id`, `spec` and the paging arguments `limit`, `offset`, `sort`, `q`. Their
results are the REST responses.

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
`AnswerFleetPlacementConsent` and `ListFleetPlacementActuations`, with the REST routes' permissions. A stale
generation and a second answer are `ALREADY_EXISTS`, an incomplete report
`FAILED_PRECONDITION`,
and a server without the service `UNAVAILABLE`. `ProjectService`
(`api/proto/project.proto`): `GrantFleetNodeRole`, `RevokeFleetNodeRole`.
Declared nodes are not served over gRPC yet.

The node's own service, `quicbaas.fleet.runtime.v1.FleetRuntime`
(`api/proto/fleet_runtime.proto`), is served on `--bind` and called by the
control plane: `Enroll`, `Spawn`, `Prompt`, `Status`, `Close`, `Heartbeat`
(bidirectional stream), `Infer` (server stream), `ListModels`, `ExecSession`
and `SigningRelay`.

## See also

[cli.md](cli.md) · [engineering.md](engineering.md) · [user.md](user.md)
