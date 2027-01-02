# Extension host and call context

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the parts under [On main](#on-main) exist.

How the host serves a plugin's services, how a plugin reaches the host, and
how a plugin's front end, secrets and outbound calls are carried. Rows
`plugin-host`, `plugin-call-context`, `plugin-kinds`, `plugin-events`,
`plugin-observability`, `plugin-providers`, `plugin-kit`, `plugin-ui`,
`plugin-secrets`, `plugin-egress`, `plugin-lifecycle` and `plugin-metering`
cite it and do not restate it.
go-trusted-platform registers its extension points with this host and has no
host of its own.

Related contracts: the plugin manifest
([plugin-manifest/engineering.md](../plugin-manifest/engineering.md)); the
capability grant
([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md));
the unit runtime contract
([native-descriptor/engineering.md](../native-descriptor/engineering.md) §4.7);
the policy model ([service-policy/engineering.md](../service-policy/engineering.md));
the cryptographic agility contract (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md)).

## On main

- §11: the listener of `pkg/pluginingress`. Nothing in quicbaasd or the node
  agent uses it yet.
- §4: `pluginset.NotCompiledError` (`pkg/pluginset`), the answer for an
  in-process plugin whose build tag is off. Every transport maps it to its
  unimplemented code.
- §3: the build tag `quicbaas_plugin_host` (`pkg/pluginhost`) and the
  configuration key `plugin_host.enabled`, `false` by default, of quicbaasd
  and of the node agent. With the key set, a build without the tag refuses to
  start, and a build with it logs a warning that it serves no plugin channel
  yet. No shipped binary carries the tag.
- §2: the names a plugin may use are reserved ([Plugin namespace](../plugin-namespace/README.md)).

The plugin channel, the handshake, the proxy, the call context, kinds, change
feeds, front ends, secret handles, egress, the plugin lifecycle and usage
reports do not exist. The rest of this page is the contract they are built to.

## 1. One front door

- A plugin's own services are plain protobuf services. The host serves them on
  every transport (REST, gRPC, QUIC, MCP, Unix and embedded) from the
  descriptor set in the package, each transport in its own wire protocol. No
  transport proxies or tunnels another.
- Every call passes the same authentication, authorization, rate limits and
  audit as a built-in service. Permissions are read only from the proto
  option; a method without one is refused.
- A sandboxed plugin's services are added and removed while the node serves
  through go-qrdb `module-runtime-surface`, reached as `sdk/go/server`. An
  in-process plugin's are registered at start-up on the module seam through
  go-qrdb `plugin-contract`'s in-process adapter.
- The hop from the host to a sandboxed plugin is gRPC on the plugin channel
  (§3). It is inter-process plumbing, not a client transport.
- There is no plugin-only API. On the plugin channel the host serves the
  platform's ordinary public API, the same services any client calls, to the
  plugin's own service principal.
- A tenant's application traffic that is not a platform API goes through the
  gateway as it does for any service.

## 2. Extension points

An extension point is data registered with the host: an id, a contract (a
proto service), a level, a scope, the publisher classes allowed (the
classes of the [capability grant](../plugin-capabilities/engineering.md) §6)
and where it is consumed. A consumer asks the host for the providers of a
point and receives a client for the contract.

Where a point is consumed is one of two values:

- `cluster`: a control-plane service asks the host for a provider.
- `node`: the node agent, or another unit on that node, asks, and receives
  the provider on that same node. The call never leaves the node.

A point's registration names one of the two, or both where its contract is
consumed in both places.

A plugin is one kind of thing, installed once into the deployment. Where its
code runs follows from the placement each of its units states
([manifest](../plugin-manifest/engineering.md) §3) and from where the points
it provides are consumed.

| Extension point | Contract | Providers |
|---|---|---|
| API surface | The plugin's gRPC services from its descriptor set, a permission on every method; QUIC keys, MCP tools and REST routes derived from the proto package ([manifest](../plugin-manifest/engineering.md) §4) | any |
| Resource kinds | A kind registered with a closed schema under the plugin's API group. The host serves create, read, update, delete, list, lookup by name, watch and status; the plugin reconciles | any |
| Change feeds | A feed per kind and per granted prefix (§7) | any |
| Storage | The plugin's own prefix `ext/<id>/` in the enabling tenant's store and object storage, through the ordinary data API under its role; never a store handle, a file, a storage path or a Raft group | any |
| Keys and secrets | The tenant's key ring `ext/<id>/` in go-xkms; secrets by handle (§10) | any |
| Scheduled work | A scheduler job whose handler is `remote:<plugin id>/<name>`; the plugin pulls runs and reports results | any |
| MCP tools | Derived from the plugin's services, scope-filtered per principal as built-in tools are | any |
| Health and status | The `plugin.v1` health message; a status document per instance (§6) | all |
| CLI commands | A command table in the manifest, rendered under the one command group `ext` (`quicbaas ext <plugin> <verb>`). A command's flags are the fields of the method's request; the CLI gets the tables and the descriptors from the server it is connected to. Text a plugin supplies is shown with control characters removed, and a destructive method asks for a confirmation the CLI draws. No binary is fetched or run on the caller's machine (plan [3574](../plans/3574.md)) | any |
| Identity providers | The identity provider contract (`identity-provider`): verify a login, onboard and offboard a tenant, report health; claims only, no call that writes a role | any |
| Provider points | One for each safe class, as data: the class, its contract, its suite and the publisher classes allowed. go-quicbaas has points for DNS records, for notification and for inference (chat, embeddings, the model inventory, health); a layer above registers its own through `sdk/go`. A provider plugin passes its class's suite before it is admitted and receives its own credential and the request, never a key, a stored secret or a tenant's plaintext. A secret-store provider is admitted only with custody class `provider-envelope`; a request to register a key-store, seal-strategy, verifier-format or storage provider is refused with a typed error (plan [3577](../plans/3577.md)) | verified |
| Front end | The plugin's web application, framed by a console (§9) | any |
| Inspection engines | The contract of the point `inspection-engine`: each request and response of a tenant's inspected traffic, answered with a verdict ([traffic inspection](../traffic-inspection/engineering.md) §7). Consumed at `node`, and at `cluster` by the member that sends a request with a secret's handle, which hands the request over with the secret redacted at the place it put it, and of the response the status only, or the halves of it, headers and body, for which the secret's manifest entry names parts in `redact`, with those parts redacted; granted only by the tenant | verified |
| Platform extension points | Registered by go-trusted-platform through `sdk/go`: network functions, compute drivers, node-image recipes | per point |

Not extension points:

- Request-path hooks are refused. No admission webhook, custom authorizer,
  storage interceptor or policy evaluator in another process: a write path
  must not fail, or open, because a plugin is down. Core changes reach a
  plugin through a change feed it subscribes to.
- In-process registrations of the core stay build-time: storage engines and
  state machines, codecs, seal strategies, authentication factors, the
  decision point, key-store backends that hold the daemon's keys, verifier
  evidence formats, the measurement register, launch-admission evaluators and
  transports. Key custody by another system is reached through go-xkms
  `kmip-backend` or an appliance, never a plugin protocol.

## 3. Channel, identity and handshake

A sandboxed instance has one route to anything: the plugin channel.

- The channel is a Unix socket in an in-memory directory that exists only
  inside that instance's sandbox. It is made when the instance starts and is
  gone when it stops; it has no name on the node. Calls in both directions
  use it. The instance has no network interface and opens no port.
- The host listens on the socket and the plugin dials it. The plugin
  listens on nothing. Every session the plugin opens begins with the
  `plugin.v1` register step, with whichever host ends it.
- Each call the host makes into the plugin is one stream of its own, which
  the plugin opened and kept waiting: the method, the call context and the
  deadline first, then the messages. The deadline, the cancel and the flow
  control are the transport's own. The plugin sets its concurrency by how
  many streams it keeps waiting; with none free the host answers
  `extension unavailable` at the deadline. The messages are part of
  `plugin.v1` (go-qrdb `plugin-contract`).
- Three independent checks precede every call served: the socket's listener
  checks that the kernel's report of who connected is that instance; the
  host that ends the TLS checks the instance's certificate in mutual TLS;
  the grant ([capability grant](../plugin-capabilities/engineering.md) §4).
- TLS on the channel ends in the plugin and in the host that serves the
  call. The platform's API is served by a control-plane member, so a
  plugin's session with the platform ends in the daemon on a member. A
  request that uses a stored secret is a call to the platform and ends in a
  member (§10). What is served on the node itself (a `node` point, the
  hand-off of an inbound connection, an outbound connection) ends in the
  host on that node. The plugin names which it wants by the TLS server name.
- The plugin sees the same thing in every isolation class: one socket path
  and its identity. In a virtual machine a relay inside the guest carries the
  bytes over the hypervisor's private channel (go-trusted-platform
  `plugin-unit-isolation`); TLS still ends in the plugin.
- On a node the node agent is the host, on a node that runs no control
  plane as well. The node agent is the process `quicbaas fleet serve`; the
  daemon on a control-plane member is `quicbaasd`. The host is one package,
  linked into both. On a node it serves the host socket, hands out the
  providers of `node` points on that node, and passes a plugin's session
  with the platform to a member over the mutually authenticated link between
  nodes (`node-link`).
- The node agent carries that session's bytes and cannot read or change
  them. The member ends the TLS, authenticates the instance by its own
  certificate, and also checks that its placement record puts that instance
  on the node whose link carried the session. The call is authorized by the
  instance's own grant. A node agent never speaks for an instance.
- A call context (§5) is signed only by a control-plane member. A node agent
  signs none.
- Where the node can read an instance's memory, in isolation class `node`,
  it can take the instance's key. In class `confidential-vm` it cannot, and
  there the node can neither read a plugin's traffic with the platform nor
  act in its name.
- A host on a node holds the signed grant record of each instance placed
  there ([capability grant](../plugin-capabilities/engineering.md) §3),
  delivered with the placement, and checks a call to a `node` point against
  it with no call to the control plane. It holds no role store and no tenant
  store.
- A plugin's services are mounted on the control-plane members only. A
  call reaches a ready instance through a member that holds one of its
  sessions, on a stream the instance keeps waiting there. An instance no
  member holds a session of answers `extension unavailable`.
- The slices, and the order in which placement per unit and `node` points
  are built, are in the plan of row `plugin-host`
  ([3557](../plans/3557.md)).

Identity:

- The instance's key is generated inside its sandbox or guest and never
  leaves it. The host writes no key into the sandbox. (Any other native unit
  gets its key from the node agent, as files: go-xkms
  `docs/attested-workload-identity/engineering.md` §5.) The node agent obtains
  the instance's certificate for that key (`unit-identity`, go-xkms
  `attested-workload-identity`); it lives one hour.
- The instance asks for it on the channel, under the TLS server name
  `identity`: the host on the node takes the certificate request, answers
  with the certificate and the trust bundle, and serves nothing else there.
  It asks for no client certificate; the kernel's report of who connected
  decides whose request it is. The other two names, `node` and `platform`,
  need the instance's certificate. The message is part of `plugin.v1`.
- On an attested node the certificate is issued only when the node's
  attestation is good and its measurement log holds that instance's launch,
  and host and instance serve each other only across a connection bound to
  attestation (go-xkms `attested-peer`, `attested-caller-gate`). A tenant's
  policy may require attestation for every plugin it enables; an instance on
  an ordinary node is then refused for that tenant.
- The certificate names the plugin's service principal, which holds the one
  role `ext.<plugin id>`.
- The principal is a record of kind service (row `service-principals`,
  plan [4027](../plans/4027.md)): one for each tenant that enabled the
  plugin, named `ext.<plugin id>`, and one in the system tenant for a plugin
  of scope `system`. Every unit and instance of the plugin acts as it. The
  plugin host manages it: only the signed grant gives it authority, binding
  another role to it is refused, and a tenant's policy only narrows it.
- It is accepted only on the plugin channel, or through the in-process
  binding for a plugin compiled in. It has no password, client secret or
  token, and every other transport refuses an identity that claims it.
- It is made at enable, cannot act while the plugin is disabled, and is
  deleted with the tenant's plugin data. Its identifier is never used again.
- A shared instance's certificate is issued in the system tenant and names
  the plugin and the instance; in a tenant it acts as that tenant's record,
  chosen only by the call context or the tenant handle (§5).

The sandboxed-plugin host is compiled under build tag `quicbaas_plugin_host`
and is off in configuration by default. A binary built without the tag has no
plugin channel and no code that opens one.

The handshake is `plugin.v1` (go-qrdb `plugin-contract`):

1. Register: the plugin presents its id, version and manifest digest. The host
   checks them against the installed package and the enabled instance, and
   answers with the version of each contract it will speak, chosen from the
   manifest's range. The host serves the current and the previous major
   version of each `stable` contract.
2. Ready: the plugin reports ready; only then are its services mounted.
3. Health: the host asks at an interval; a failed answer is §6.
4. Stop: the host asks the plugin to stop within a deadline, unmounts its
   services, and then ends the instance.

A mismatch at step 1 is a typed error naming the contract and the versions,
and nothing is mounted. An in-process plugin has no channel and no handshake:
the in-process adapter registers it at start-up under its own service
principal.

## 4. Proxied calls

- The host authenticates the caller, authorizes the permission the method
  requires, applies the plugin's rate limit and writes the audit record. Only
  then is the call forwarded.
- Every forwarded call carries a deadline, a call context (§5) and a circuit
  breaker per plugin instance.
- Typed errors, mapped by every transport: `extension unavailable` (the
  instance is not ready, the breaker is open, or the deadline passed),
  `extension disabled` (installed and not enabled for this tenant),
  `extension revoked`, and `extension not compiled` (an in-process plugin
  whose build tag is off, naming the plugin and the tag).
- The host's start never waits on a plugin, and a failing plugin makes the
  host report `degraded: <plugin id>`, never unhealthy.

## 5. Call context

The plugin never names a tenant. Every call the host forwards carries a call
context: a token the host signs.

| Field | Holds |
|---|---|
| caller | The user's subject and tenant, as the host authenticated them |
| permission | The permission the method required |
| plugin | The plugin id and the instance the call was forwarded to |
| binding | A digest binding the token to this request |
| issued, expires | The lifetime; never longer than the forwarded call's deadline |
| signature | The host's signature over the fields above |

Rules:

- The plugin verifies the signature against the trust bundle it holds with
  its certificate, and the binding against the request, before it acts.
- A call the plugin makes while serving the request hands the context back.
  The host verifies it, reads the tenant from it, re-resolves the user's roles
  itself, and allows the call only when both the plugin's grant and the user's
  own permissions allow it. The plugin's word about the user is never trusted.
- Work with no user: the plugin asks the host for a tenant handle. One is
  issued only while that tenant's enablement stands. A call on a handle runs
  with the grant alone, in that tenant, and is audited as the plugin's own
  act. A handle for a tenant that has not enabled the plugin, or has disabled
  it, is refused.
- A tenant-scoped call carries a context or a handle; the host takes the
  tenant from it and from nothing else.
- A context is refused when it is expired, bound to another plugin or
  instance, or presented by an identity other than the one it names. One
  exception, and of the expiry alone: on an export of logs, metrics or traces,
  which allows nothing, a context still names its tenant until one minute
  after it has expired, while that tenant's enablement stands. The host's
  signature, the plugin, the instance and the identity that presents the
  context are checked there as on every other call, before the tenant is read,
  and a context that fails one of them names no tenant.
- Every audit record of a proxied call and of a call made with a context
  names both principals.
- No algorithm is fixed: the signature scheme and the binding digest are
  identified parameters carried in the token, per the cryptographic agility
  contract. Defaults: the scheme of the host's node identity key, and
  SHA-256.

## 6. Health, status and configuration

- Health is the `plugin.v1` health message. Restart, backoff and the restart
  budget are the supervisor's (row `unit-supervision`); over budget the
  instance stays down and is reported.
- A status document per instance: version, generation, ready, conditions, the
  contract versions in use.
- An instance of tenancy `tenant` is started for its tenant on first use and
  stopped when idle.
- Configuration is one document validated against the manifest's schema and
  stored as the plugin's configuration object. A change is a new generation,
  delivered over the plugin channel; the plugin reports the generation it
  runs. Secrets appear in it only as handles.
- Logs, metrics, traces and audit records carry plugin id, version, tenant
  and instance; host health reports each plugin separately
  (row `plugin-observability`, plan [3570](../plans/3570.md)).
- A plugin sends logs, metrics and traces to the host on its channel in the
  OpenTelemetry protocol. The receiver is a method of the ordinary host API
  on the unit's socket, open to every unit. An instance's standard output
  and error are log lines as well.
- The host writes those labels itself and drops any of those names the
  plugin set. For an instance shared by tenants the tenant comes from the
  call a record belongs to; a record that belongs to no call carries no
  content: its time, kind, size and instance are kept. Audit records are written by the host, never sent by the
  plugin.
- A tenant's log lines and traces go to that tenant: to its own store, and to
  the destination its administrator names. They never go into the daemon's
  own log, which gets the plugin's id, the instance and counts. What waits on
  a node's disk is encrypted under a key of the tenant. A build without
  tracing drops a plugin's traces and says so in the status.
- A plugin's metrics appear on the daemon's metrics route under the host's
  labels and the names its package declares (manifest field `metrics`). Every
  other series and label goes to the tenant alone.
- Defaults an operator's policy changes: an instance sends at most 1 MiB of
  telemetry a second and holds at most 2000 metric series; over a limit
  records are dropped and counted.

## 7. Kinds and change feeds

Kinds (row `plugin-kinds`, plan [3562](../plans/3562.md)):

- The host serves every registered kind from its schema
  ([manifest](../plugin-manifest/engineering.md) §6); no plugin code is in
  the request path. Validation is the schema; a reconciler rejects through
  `status`.
- An object of a registered kind is the tenant's. It is stored in the
  tenant's store outside the plugin's own prefix and reached only through
  the kind's API, under permissions `ext.<id>.<kind>:<action>`.
- The reconciler writes `status` and finalizers and never `spec`. Objects it
  creates are of class `controller` with an owner reference.
- A kind is writable in a tenant only while the plugin is enabled there.
  While the plugin is disabled for the tenant, or held, the objects of its
  kinds are readable and not writable: read, list, watch and export work; a
  create, an update, a delete and an `apply` are refused with the typed
  disabled error, and prune leaves them alone. Removing the plugin starts
  the retention its manifest states (row `plugin-data`); when it ends the
  objects are deleted, and what they own goes with them. The removal shows
  how many.
- A delete of an object with finalizers waits for its reconciler. A store
  outage stops reconciliation, not running instances.

Change feeds (row `plugin-events`, plan [3563](../plans/3563.md)):

- A plugin follows its own kinds, its own data, and any built-in kind for
  which its grant holds the `watch` permission. `Watch` is a verb of the
  descriptor API and of every kind in the kind table (`iac-contract`), for
  every client. A feed delivers only what a read of the same object would
  return to the same caller.
- A change feed is list-then-watch with a resume revision: at least once,
  ordered per object. The consumer keeps its revision. A consumer behind the
  compaction point receives the compaction error, lists, and resumes.
- A feed is go-qrdb's watch. Its buffer per watcher is the window, and the
  host adds no buffer. A consumer that stalls is evicted with a typed error
  and resumes from its revision.
- A feed is opened under a call context or a tenant handle (§5) and ends
  when that tenant's enablement ends.

## 8. Levels

At version 1 of the platform every contract of this page is at level
`stable`: the extension host protocol (the handshake, the call context,
health and configuration delivery, the front-end bridge), kind registration
and the schema subset, the provider contracts, the unit runtime contract,
the change-feed semantics, the two outbound paths with the uses of a secret,
traffic inspection as [its page](../traffic-inspection/engineering.md) §11 lists,
the telemetry receiver, the usage report, the lifecycle verbs
and the host API a plugin calls (`sdk/go`). Levels are listed in SPEC row
`public-surface-stability` and returned by the discovery verb.

## 9. Front ends

Every plugin, ours included, takes one path. No screen is generated from a
descriptor, no plugin screen is compiled into a console, and no plugin script
runs in a console's origin.

- The plugin ships its own web application, built with anything, in its
  signed package. The host serves it from an origin of the plugin's own,
  distinct from every console's and every other plugin's.
- That origin is a host name of the plugin's own on a content domain:
  `<label>.<content domain>`. The content domain is a setting of the
  deployment, a trusted domain kept apart from every console's host name;
  it is refused when it is a console's host, under one or over one, and a different
  registered domain is recommended. The platform issues the certificate
  through go-xkms and publishes the name through row `dns`. A local install
  uses names under `localhost`. A deployment with no content domain serves
  no plugin front end (plan [3815](../plans/3815.md)).
- Every response carries the `sandbox` content security policy, so the page
  has an origin of its own even when it is opened outside the frame.
- Each file served is checked against the hash list in the signed package; a
  file not on the list, or with another hash, is not served.
- A console shows it in a sandboxed frame that allows scripts and forms only.
  The frame cannot navigate the top window or draw outside itself.
- The content security policy of the plugin's origin allows scripts and
  connections to that origin only, and framing only by the consoles. It
  names the plugin's host name itself, never a keyword whose meaning changes
  inside a sandbox.
- The frame's calls carry a short-lived token scoped to the plugin's grant
  and the signed-in user. The plugin never sees the console's session. Each
  call is authorized as §5 states.
- A method marked destructive in its proto is refused by the host without a
  confirmation the console itself draws, naming the plugin. The host holds
  the call, tells the console that opened the token, and runs it only after
  an answer given with the user's own session for that one request; with no
  answer in two minutes the call ends in a typed error.
- Console chrome, the catalog and every permission prompt are core screens.

The bridge is a fixed set of messages between console and frame; a message of
any other type is dropped.

| Message | Direction | Carries |
|---|---|---|
| hello | both | The bridge version, the plugin id, the session token |
| theme | console to frame | The design tokens |
| size | frame to console | The height the content needs |
| title | frame to console | The page title the console shows |
| route | console to frame | The route inside the plugin, from a deep link or the back button |
| navigate | frame to console | A route the console moves to |

- Design tokens (colours, type, spacing) are sent as CSS variables on load and
  on theme change. A kit of framework-neutral web components on those tokens
  is optional.
- A standalone shell speaks the same bridge, so a plugin and its front end run
  against the test host with no console checkout.
- go-trusted-platform `plugin-console` shows the same frame in the platform
  console and holds no bridge, token or serving rule of its own.

## 10. Egress and secrets by handle

An instance has no network interface. It has two outbound paths, both
methods of the ordinary host API and both on the plugin channel.

| Path | Served by | Carries |
|---|---|---|
| A connection | The host on the instance's node | A TCP stream or a UDP flow to a name and a port. Any protocol and any SDK; any TLS is the plugin's own. No stored secret |
| A request with a handle | A control-plane member, inside the plugin's TLS session with it | One HTTPS request into which the member puts a stored secret. The node agent carries it and cannot read it |

Egress (row `plugin-egress`, plan [3813](../plans/3813.md)):

- A manifest entry is an exact host and port, or a pattern: a name with one
  leading wildcard label, or `*` for a host the tenant names freely. The
  operator approves the entry at install. Under a pattern the tenant's
  administrator names the hosts at enable; they are in the tenant's signed
  grant, and the instance, serving that tenant, reaches only those.
- The host resolves the name through go-xkms `validating-resolver`. A
  `bogus` or `indeterminate` result is refused; an `insecure` result, a
  proof that the zone is unsigned, is accepted. The host dials the address
  it checked; there is no second lookup.
- The address is checked after the lookup. Loopback, link-local, multicast
  and unspecified addresses, this node's and the cluster's are refused
  always, an IPv4 address written as IPv6 included. A private or
  unique-local address is refused unless the operator's admission policy
  names its range for that package
  ([capability grant](../plugin-capabilities/engineering.md) §7).
- Every refusal is a typed error and an audit record.
- The approved list is enforced as `workload-network` egress rules with the
  peer form `host` ([policy model](../service-policy/engineering.md) §4),
  written for each instance from the grant; default deny. A wider list in
  an upgrade holds the upgrade until it is approved.
- The connection path is the one `unit-network` uses for every unit's
  outbound connections.
- Defaults an operator's policy changes: 64 open connections for an
  instance; a connection idle for 5 minutes is closed.
- A connection is carried untouched unless the tenant turned inspection on
  for it. Then the host ends the plugin's TLS with a certificate minted
  under the tenant's inspection authority, after it has checked the real
  host's certificate, and decides by method and path as well
  ([traffic inspection](../traffic-inspection/engineering.md)). Every hop is
  encrypted in both states.
- An entry may carry methods, path prefixes and a pin of the outside host's
  key. The operator's ceiling may carry a deny list, which wins over every
  allow.

Secrets (row `plugin-secrets`, plan [3814](../plans/3814.md)):

- A secret a tenant stored is never read by a plugin and never leaves the
  control plane. A tenant administrator stores it in the tenant's secret
  store and binds it to the plugin; the plugin holds a handle.
- A stored secret is used in two ways, and the manifest declares which
  beside the handle. For sign it also names the key's type and, where the
  scheme needs one, a fixed prefix put before the value at import:

  | Use | What happens | What the plugin holds |
  |---|---|---|
  | Send | A member puts the secret into one HTTPS request to the host the handle names, at the place the manifest declares (a named header after a fixed prefix, basic authentication, or a field of the body), and returns the response | Nothing, or the short-lived credential a login or a token call returns |
  | Sign | The secret is a key in the plugin's key ring that cannot be exported; the plugin asks the key API for a signature or a message authentication code | The signature |

- No form names a provider. Helpers for OAuth 2 client credentials, a
  session login, an AWS session and Signature V4 are in the plugin kit,
  built on send and sign.
- A provider that accepts federation needs no stored secret: the platform's
  identity is exchanged for the provider's short-lived credential (go-xkms
  `provider-identity`).
- No call returns a stored value. The plugin's role holds no permission on
  the secret store. The member reads the value as the outbound service's
  own principal, whose one permission is to read a secret a standing grant
  binds.
- A request with a handle is `https` and TLS 1.3 only. The member checks the
  outside host's certificate. A redirect is not followed with the secret; a
  secret is sent only to the host its handle names.
- A response that carries the value's bytes is cut off with a typed error
  and audited.
- Where the secret's key policy carries a release condition, the member uses
  the secret only for an instance whose evidence meets it (go-xkms
  `attested-key-release`).
- A handle of another tenant or of another plugin is refused with a typed
  error.
- Defaults an operator's policy changes: a request with a handle carries at
  most 32 MiB each way and runs at most 5 minutes.
- A request with a handle is held to the same rules by method and path, the
  same budgets and the same record as an inspected connection; nothing is
  minted, because the member is the TLS client. The member hands the
  request to the tenant's inspection engines as well, with the secret
  redacted at the place it put it. Of the response it hands over the
  status only, or the halves, headers and body, for which the secret's
  manifest entry names parts in `redact`, with those parts redacted
  ([traffic inspection](../traffic-inspection/engineering.md) §7).
- A plugin compiled in is part of the daemon and takes a provider's
  credential from go-xkms `provider-identity`; it holds no handle.

## 11. Ingress

A plugin instance holds no listener (row `plugin-ingress`, plan
[3842](../plans/3842.md)). The host holds it: package `pkg/pluginingress`,
pure Go with no build tag, so quicbaasd and the node agent can link the same
listener. Neither does yet.

- The host opens a TCP or UDP socket on each endpoint (address, port,
  protocol) of the list it is given, and closes an endpoint that leaves the
  list with every connection in flight on it. A list that cannot be opened
  whole opens nothing.
- Each connection or datagram reaches the handler with the client's address
  and the listener. The handler is given the bytes, never the socket.
- The rate limit runs in the listener, per client address and per endpoint,
  before the handler is called: a TCP connection over it is closed with no
  byte read, a datagram over it is dropped, and both are counted. An IPv4
  client is keyed by its address, an IPv6 client by its /64 prefix. Defaults:
  20 new connections a second with a burst of 40, and 200 datagrams a second
  with a burst of 400. An endpoint keeps a bucket for at most 65536 clients; past that, idle
  buckets are swept and the rest share one overflow bucket of the same rate.
- The host also bounds its open connections (4096), the datagrams of one
  endpoint a handler holds at once (1024) and the size of a datagram (65507
  bytes); over each the connection is closed or the datagram dropped and
  counted.
- A handler that fails or panics loses that connection or datagram; the
  listener keeps serving.
- A port below 1024 needs `CAP_NET_BIND_SERVICE` (or a kernel
  `net.ipv4.ip_unprivileged_port_start` at or below it): without it the list
  is refused with `ErrPrivilegedPort` and nothing of it is opened.
- The address of an endpoint is handed in with the list; the package names
  no platform. Under go-trusted-platform it is a service address of its
  `service-vip` or its gateway: the platform routes the address to a node
  whose host holds the listener and keeps the client's source address, so
  the same listener takes it, and the client's address, and the rate limit
  keyed on it, are read from the connection or datagram as it arrives
  (go-trusted-platform `plugin-host-for-agent` and
  `plugin-listener-rate-limit`). The exposure document is the same on both
  layers.

The approved list decides which endpoints are opened (package
`pkg/pluginingress/approval`):

- The list is a signed policy document of kind `workload-network`
  ([policy model](../service-policy/engineering.md) §4) in the system tenant,
  under a name of the package's own. A document of any other tenant approves
  nothing.
- An endpoint is opened only when the document selects the unit and an
  `ingress` rule lists its protocol and port with the peer `0.0.0.0/0`, or
  `::/0` for an IPv6 address. The listener admits any client, so a rule that
  names no port or narrower clients opens nothing. The document selects units
  of its own tenant only, so a unit recorded under any other tenant is refused.
- The document is verified on every read. When it is absent, does not verify
  or cannot be read, every endpoint is refused.
- Each refused endpoint is a typed error (`ErrNotApproved`) and an audit
  record, and is closed if it was open. The approved endpoints of the same
  list are open all the same.
- The list is read when the endpoints are applied; whoever holds the listener
  applies them again when the document changes.

The approval of the ports at install, the hand-off on the plugin channel and
the placement on each node are later slices of the plan.

## 12. Lifecycle

Row `plugin-lifecycle`, plan [3566](../plans/3566.md). Every verb is served
on every transport.

- Install, upgrade, hold and uninstall are the operator's. Enable,
  configure, disable, export and remove are the tenant administrator's, and
  the operator's for a plugin of scope `system`.
- One generation of a package is one `Release` of the service plane, and
  the rollout controller of row `services` moves its instances. The host
  adds no rollout of its own.
- An upgrade moves every tenant whose grant covers the new version, one
  tenant's instances at a time, with health checked and return to the
  previous generation on failure. A tenant that must approve a wider request
  keeps the earlier version until it approves. The operator may set a date
  after which the earlier version is removed; a tenant that has not approved
  by then has the plugin disabled, its data kept. With no date set the
  earlier version is kept 30 days.
- A plugin reads the data its previous version wrote. Otherwise its manifest
  says the upgrade cannot be returned from; whoever installs confirms that
  first, and the rollout does not return past it.
- The host exports a tenant's plugin data with no plugin code: every record
  under the plugin's prefix and every object of its kinds, in one documented
  archive. It works for a plugin that is disabled, held or revoked, and
  through the retention. A plugin may also declare an export of its own
  ([manifest](../plugin-manifest/engineering.md) §3), run as a job while it
  is enabled.
- Removing the plugin from a tenant starts the retention its manifest
  states. Uninstall is refused while any tenant has the plugin enabled or is
  inside its retention (row `plugin-data`).
- States for a tenant: enabled; disabled; removed and inside its retention;
  gone. For the deployment: installed; held; uninstalled.
- A plugin compiled in has no lifecycle at run time
  ([manifest](../plugin-manifest/engineering.md) §1).

## 13. Usage a plugin reports

Row `plugin-metering`, plan [3576](../plans/3576.md).

- A plugin reports a count of a usage dimension its manifest declares,
  through one method of the host API. An undeclared dimension is refused
  with a typed error.
- The tenant comes from the call context or the tenant handle (§5). A report
  carries an identifier, and a retry is counted once.
- go-qrdb keeps the counts per tenant, dimension and hour (go-qrdb
  `tenant-usage-record`), and every record says the plugin reported it. What the platform measures itself is not reported by
  a plugin.
