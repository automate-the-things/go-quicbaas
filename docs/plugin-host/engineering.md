# Extension host and call context

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

How the host serves a plugin's surface and how a plugin calls the host. Rows
`plugin-host`, `plugin-call-context`, `plugin-kinds`, `plugin-events`,
`plugin-observability`, `plugin-providers` and `plugin-kit` cite it and do
not restate it. go-trusted-platform registers its extension points with this
host and has no host of its own.

Related contracts: the plugin manifest
([plugin-manifest/engineering.md](../plugin-manifest/engineering.md)); the
capability grant
([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md));
the unit runtime contract
([native-descriptor/engineering.md](../native-descriptor/engineering.md) §4.7);
the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`).

## 1. One front door

The extension host is a module of the unified API server. Every plugin
surface is reached through it, on every transport, behind the same
authentication, authorization, rate limits and audit as a built-in surface.
The host mounts what the manifest declares under the plugin's namespace and
proxies each call to the plugin's unit over mutual TLS. A plugin's own
listener is unreachable from outside its unit's network policy. Traffic that
is a tenant's application traffic, and not a platform API, goes through the
gateway as it does for any service.

## 2. Extension points

An extension point is data registered with the host: an id, a contract (a
proto service), a level, a scope and the provider classes allowed (the
classes of the [capability grant](../plugin-capabilities/engineering.md) §6).
A consumer asks the host for the providers of a point and receives a client
for the contract.

| Extension point | Contract | Providers |
|---|---|---|
| API surface | The plugin's gRPC services with a permission on every method; optional REST routes, each with a permission. Mounted under the plugin's namespace on every transport | any |
| Resource kinds | A kind registered with a closed schema under the publisher's API group. The host serves create, read, update, delete, list, lookup by name, watch and status; the plugin reconciles | any |
| Events and reconcilers | A change feed per kind and per granted prefix (§7) | any |
| Storage | Tenant-scoped namespaces in the store and in object storage, through the host API under the plugin's identity; never a store handle, a file or a Raft group | any |
| Keys and secrets | A key ring under the plugin's namespace; use by identity, release on the unit's evidence; secrets by reference in configuration | any |
| Scheduled work | A scheduler job whose handler is `remote:<plugin id>/<name>`; the plugin pulls runs and reports results | any |
| MCP tools | Tools declared in the manifest with a permission each; registered namespaced and scope-filtered per principal as built-in tools are | any |
| Health and status | Readiness and watchdog on the notify socket; a status document per plugin (§6) | all |
| CLI commands | A command table in the manifest; rendered under one fixed command group; no binary is fetched or run on the caller's machine | any |
| Providers behind a network protocol | DNS-01 and DNS zone providers, notification channels, each through a small contract per provider type | verified |
| Platform extension points | Registered by go-trusted-platform through `sdk/go`: console panels, network functions, compute drivers, node-image recipes | per point |

Not extension points:

- **Request-path hooks are refused.** No admission webhook, custom
  authorizer, storage interceptor or policy evaluator in another process: a
  write path must not fail, or open, because a plugin is down.
- **In-process registrations stay build-time and first party**: storage
  engines and state machines, codecs, seal strategies, authentication
  factors, the decision point, key-store backends that hold the daemon's
  keys, verifier evidence formats, the measurement register, launch-admission
  evaluators and transports. Key custody by another system is reached through
  KMIP (go-xkms `kmip-backend`) or an appliance, never a plugin protocol.

## 3. Handshake

1. The plugin's unit starts with the three endpoints of the unit runtime
   contract and connects to its host socket with mutual TLS under its own
   identity.
2. It presents its plugin id, version and manifest digest. The host checks
   them against the installed package and the enabled instance.
3. The host answers with the version of each host contract it will speak,
   chosen from the manifest's ranges, and the address the plugin must serve
   its declared services on. The host serves the current and the previous
   major version of each `stable` contract.
4. The plugin reports ready on its notify socket; only then is its surface
   mounted.

A mismatch at step 2 or 3 is a typed error naming the contract and the
versions, and the surface is not mounted.

## 4. Proxied calls

- The host authenticates the caller, authorizes the permission the manifest
  declares for the method, route or tool, applies the plugin's rate limit and
  writes the audit record. Only then is the call forwarded.
- Every forwarded call carries a deadline, a call context (§5) and a circuit
  breaker per plugin instance.
- Typed errors, mapped by every transport: `extension unavailable` (the unit
  is not ready, the breaker is open, or the deadline passed), `extension
  disabled` (installed and not enabled for this tenant), and `extension
  revoked`.
- The host's start never waits on a plugin, and a failing plugin makes the
  host report `degraded: <plugin id>`, never unhealthy.

## 5. Call context

Every call the host forwards to a plugin carries a call context: a token the
host signs.

| Field | Holds |
|---|---|
| caller | The caller's subject and tenant, as the host authenticated them |
| permission | The permission the method, route or tool required |
| plugin | The plugin id and instance the call was forwarded to |
| binding | A digest binding the token to this request |
| issued, expires | The lifetime; never longer than the forwarded call's deadline |
| signature | The host's signature over the fields above |

Rules:

- The plugin verifies the signature against the host's trust bundle from its
  identity files, and the binding against the request, before it acts.
- A host API call the plugin makes while serving the request presents the
  context. The host verifies it, re-resolves the caller's roles itself, and
  authorizes with the **intersection** of the plugin's grant and the caller's
  permissions. The plugin's word about the caller is never trusted.
- A host API call without a context runs with the grant alone and is audited
  as the plugin's own act.
- A context is refused when it is expired, bound to another plugin or
  instance, or presented by an identity other than the one it names.
- Every audit record of a proxied call and of a host API call names both
  principals.
- No algorithm is fixed: the signature scheme and the binding digest are
  identified parameters carried in the token, per the cryptographic agility
  contract. Defaults: the scheme of the host's node identity key, and
  SHA-256.

## 6. Health, status and configuration

- Readiness and watchdog are the notify socket's; restart, backoff and the
  restart budget are the supervisor's (row `unit-supervision`). Over budget
  the unit stays down and is reported.
- A status document per plugin instance: version, generation, ready,
  conditions, the contract versions in use.
- Configuration is one document validated against the manifest's schema and
  stored as the plugin's configuration object. A change is a new generation,
  delivered to the plugin over the host socket; the plugin reports the
  generation it runs.
- Logs, metrics and traces are collected by the node agent and labelled with
  plugin id, version, tenant and instance.

## 7. Kinds and change feeds

- The host serves every registered kind from its schema; no plugin code is in
  the request path. Validation is the schema; a reconciler rejects through
  `status`.
- A change feed is list-then-watch with a resume revision: at least once,
  ordered per object. A consumer behind the compaction point receives the
  compaction error, lists, and resumes.
- Back-pressure is a bounded window per consumer. A consumer that stalls is
  disconnected and resumes from its cursor; the host never buffers without
  bound.
- A delete of an object with finalizers waits for its reconciler. A store
  outage stops reconciliation, not running units.

## 8. Levels

At version 1 of the platform: the extension host protocol (handshake, call
context, health and configuration delivery), kind registration and the
provider contracts are at level `preview`; the unit runtime contract, the
change-feed semantics and the host API a plugin calls are `stable`. Levels
are listed in SPEC row `public-surface-stability` and returned by the
discovery verb.
