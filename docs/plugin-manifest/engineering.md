# Plugin manifest and package

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the parts under [On main](#on-main) exist. Plan: [3556](../plans/3556.md).

What a plugin is, what its package holds, the fields of its manifest and the
names it may use. Rows `plugin-manifest`, `plugin-namespace`,
`distribution-plugins`, `static-units`, `system-units`, `plugin-kinds`,
`plugin-lifecycle` and `plugin-admission` cite it and do not restate it.
go-trusted-platform's plugin rows use the same manifest; there is no second one.

Related contracts: the extension host and call context
([plugin-host/engineering.md](../plugin-host/engineering.md)); the capability
grant ([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md));
the unit and native descriptor schema
([native-descriptor/engineering.md](../native-descriptor/engineering.md));
the policy model ([service-policy/engineering.md](../service-policy/engineering.md));
the cryptographic agility contract (planned in [go-xkms](https://github.com/jeremyhahn/go-xkms)).

## On main

- §4: the reservation table and the checks on names
  ([Plugin namespace](../plugin-namespace/README.md)).
- §3: `pkg/systemunits` embeds a `plugin.yaml` and a unit template
  (`unit.json`) for each first-party unit. The server does not start them. Its
  decoder is closed and knows only the fields those units use: `apiVersion`,
  `id`, `version`, `contract`, `runs`, `permissions.calls`, `scope`, `tenancy`,
  `isolation` and `units`.
- §3, `tags`: `pkg/pluginset` holds the typed error for a plugin whose build
  tag is off (`NotCompiledError`), and every transport maps it to its
  unimplemented code. No plugin returns it yet.

No package format, install verb, `quicbaas plugin` command, lock file or
signature check of a package exists, and the go-qrdb release in `go.mod` has no
plugin contract. The rest of this page is the contract they are built to.

## 1. What a plugin is

A plugin is code outside the core that serves plain protobuf services and
implements extension points under its own id, principal and grant. The
contract is go-qrdb `plugin-contract`: the manifest `plugin.yaml`, the
protocol `plugin.v1`, and the rule that the host serves a plugin the
platform's ordinary public API under the plugin's own principal. There is no
plugin-only API and no second authorization engine.

A plugin is one of two kinds. Trust separates them:

| | In process | Sandboxed |
|---|---|---|
| Whose code | Ours only, Go | Any publisher, any language |
| How it arrives | Compiled in under its build tag from the distribution's lock file (`distribution-plugins`, go-qrdb `plugin-lock`) | A signed package installed by address (§2) |
| Added and removed | At build | At run time |
| Switched off | By configuration at start-up, never at run time | Disabled per tenant, uninstalled by the operator |
| Runs | On go-qrdb's module seam through the in-process adapter | As units in an isolation class of its own ([capability grant](../plugin-capabilities/engineering.md) §6), started by the host |
| Held to its grant by | Its own service principal, review, and the import guard: it imports only the contract module | The sandbox, the plugin channel and its own service principal |

- A Go plugin written on the SDK runs in either kind from the same source.
  Each layer re-exports the contract module in its own `sdk/go` and a plugin
  imports its parent's only; go-quicbaas's is `sdk/go/plugin` (`plugin-kit`).
- Nothing is loaded into a running daemon: no shared object, no Go `plugin`
  package, no interpreter or install script, no source built on a node.
- A sandboxed plugin reaches the host only through the plugin channel
  ([extension host](../plugin-host/engineering.md) §3); it has no network
  interface and no listener a caller can reach.
- go-quicbaas's services outside the core ship a plugin manifest
  (`system-units`). A plain tenant workload has no manifest, no extension
  point and no grant beyond its role.

## 2. Package

A sandboxed plugin is one OCI artifact in the platform registry (row
`oci-registry`, `pkg/ociregistry`).

| Part | Carried as |
|---|---|
| The manifest (§3) | The artifact's configuration |
| The descriptor set of its services, kind schemas, policy documents | Layers |
| Its front end: the bundle and the hash list of every file in it | Layers ([extension host](../plugin-host/engineering.md) §9) |
| Unit images | Referenced by digest, never by tag |
| SBOM and provenance | OCI referrers of the package |
| Signature and transparency-log entry | §5 |

Layers may be encrypted as images are (row `image-encryption`).

Install is by address, a GitHub repository and version or an OCI reference:
`quicbaas plugin install <address>`, served on every transport
(`plugin-lifecycle`). The plugin manager resolves the address to one digest,
verifies the package through go-xkms (§5), admits it against the admission
policy ([capability grant](../plugin-capabilities/engineering.md) §7) after
showing the operator its capabilities, egress list and isolation class,
copies it by digest into the node's registry, records the decision in the
store, the audit log and go-xkms's transparency log, and registers the
permissions the plugin defines (§4). A node never builds source. Nothing runs
until a tenant administrator enables the plugin, or the operator grants a
plugin of scope `system`.

An in-process plugin has no package on a node. Its lock entry names its
repository, version and digest, and the importing file is generated from the
lock. At start-up the host checks each compiled manifest (contract version,
unique id, declared services present), refuses to start on a missing required
dependency and turns off only the feature of a missing optional one, refuses a
data directory written by a plugin the build lacks, registers every plugin not
switched off, and reports the set (id, version, digest) on the version command
and the status API (`distribution-plugins`).

A static set in a node package is the same manifest type, read from the node
image (native descriptor schema §7a, `static-units`).

## 3. Manifest

The manifest is `plugin.yaml`: a closed schema with an `apiVersion` and a
served-versions list, an unknown field refused. go-qrdb `plugin-contract` owns
the schema; go-quicbaas adds the fields marked below. No field claims who
published the package: the publisher is read from the signature (§5).

| Field | Owner | Holds | Rule |
|---|---|---|---|
| `apiVersion` | go-qrdb | The schema version | One the host serves |
| `id`, `version` | go-qrdb | The plugin id (§4) and a semantic version | The id form of §4 |
| `contract` | go-qrdb | The range of contract versions the plugin speaks | A range the host does not serve is refused, naming the contract and the versions |
| `runs` | go-qrdb | `in-process`, `sandboxed` or both | `in-process` only for an id of ours |
| `services` | go-qrdb | The descriptor set path and the proto packages | Every method carries the permission option; the package is the one §4 derives |
| `tags` | go-qrdb | The build tags an in-process plugin is compiled under | Existing tags keep their names; a build without the tag answers `extension not compiled` |
| `requires` | go-qrdb | Each extension point or other plugin's contract the plugin needs, with a version range and whether it is optional | A required one missing refuses the install, and for an in-process plugin the start; an optional one missing turns off only that feature |
| `permissions` | go-qrdb | `defines`: the permissions the plugin's methods require; `calls`: the host API permissions it requests | Defined ones lie under `ext.<id>.` |
| `scope` | go-quicbaas | `tenant` or `system` | `system`: granted by the operator, acting inside a tenant only on its delegation |
| `tenancy` | go-quicbaas | `tenant` (default) or `shared` | [Capability grant](../plugin-capabilities/engineering.md) §3 |
| `isolation` | go-quicbaas | The minimum isolation class | Raised to the floor, never lowered |
| `units` | go-quicbaas | The service descriptors of the units the package runs (native descriptor schema §3 and §7a) | Each unit states its placement in its descriptor's `scale`, the terms of `service-scale`: a service, the default (`scale.replicas`), or one per node matching a node selector (`scale.perNode`). A unit placed one per node is scope `system` only ([capability grant](../plugin-capabilities/engineering.md) §1) |
| `egress` | go-quicbaas | Each outside host and port. The host is an exact name, or a pattern: a name with one leading wildcard label, or `*`. An entry may carry the methods and path prefixes the plugin uses, and a pin of the outside host's key ([traffic inspection](../traffic-inspection/engineering.md) §5) | Approved by the operator at install. Under a pattern the tenant's administrator names the hosts at enable ([extension host](../plugin-host/engineering.md) §10) |
| `secrets` | go-quicbaas | The secret handles the plugin uses. Each states its use: `send`, with the egress host it is sent to and the place (`header` with a name and a prefix, `basic`, or `body` with a field), or `sign`, with the key's type (`key`, an asymmetric type or `hmac`) and an optional `prefix` put before the value at import. For `send`, `redact` beside `place` names the parts of the response that a tenant's detection engines see redacted, in two lists: `headers`, header names, and `body`, field names, as in `redact: {headers: [Set-Cookie], body: [access_token]}` | Bound by a tenant administrator; never a value ([extension host](../plugin-host/engineering.md) §10). Where `redact` names nothing, an engine receives the status of the response only; headers and body stand alone ([traffic inspection](../traffic-inspection/engineering.md) §7) |
| `listeners` | go-quicbaas | Each listener of a protocol that is not a platform API, with its purpose | `in-process` only; opened through the host with the host's TLS, authentication, rate limit and audit. A sandboxed plugin opens no port |
| `frontEnd` | go-quicbaas | The bundle, its hash list and its entry file | [Extension host](../plugin-host/engineering.md) §9 |
| `provides` | go-quicbaas | Extension points with contract versions; kinds with schemas and writer class (§6); the command table: for each command its verb, its method and, optionally, positional arguments, help text and the columns of the output | Each command names a declared API method; its flags are the fields of that method's request (`plugin-commands`) |
| `requests` | go-quicbaas | Devices and mounts | [Capability grant](../plugin-capabilities/engineering.md) §2 |
| `configuration` | go-quicbaas | A schema for the configuration document | Closed; secrets only by handle |
| `data` | go-quicbaas | The retention after a tenant removes the plugin; optionally an export of the plugin's own, its format and its job; `returnable`, `true` by default, `false` when the earlier version cannot read what this one writes | Read by `plugin-lifecycle`. An upgrade to a version with `returnable: false` needs the installer's confirmation. The host's own export needs no declaration ([extension host](../plugin-host/engineering.md) §12) |
| `metering` | go-quicbaas | The usage dimensions reported | An undeclared one is refused (`plugin-metering`) |
| `metrics` | go-quicbaas | The names of the series the daemon's metrics route shows | A series of another name goes to the tenant alone (`plugin-observability`) |

- The `units` field is a list of paths to service descriptors in the
  package. The slices that build placement per unit are in the plan of row
  `plugin-host` ([3557](../plans/3557.md)).

A complete manifest of an outside publisher's plugin:

```yaml
apiVersion: plugin.automatethethings.com/v1
id: com.example.billing
version: 1.4.0
contract: ">=1.0 <2.0"
runs: [sandboxed]
services: {descriptorSet: services.binpb, packages: [ext.com.example.billing.v1]}
permissions:
  defines: [{resource: ext.com.example.billing.invoices, actions: [read, write]}]
  calls: ["users:read"]
scope: tenant
tenancy: tenant
isolation: container
units: [units/billing.yaml]
egress: [{host: api.payments.example.net, port: 443}]
secrets: [{handle: payments-api-token, use: send, egress: api.payments.example.net, place: {header: Authorization, prefix: "Bearer "}}]
frontEnd: {bundle: ui.tar.gz, hashes: ui.sha256list, entry: index.html}
provides:
  kinds: [{name: Invoice, schema: kinds/invoice.schema.json, writerClass: api}]
  commands: [{verb: invoices list, method: ext.com.example.billing.v1.InvoiceService/List}]
requests: {devices: [], mounts: []}
configuration: {schema: config.schema.json}
data: {export: jsonl, retention: 30d}
metering: [invoices-issued]
```

## 4. Namespaces

A plugin has one id on every surface, and every name it adds derives from that
id. No built-in name lies inside a reserved plugin namespace. One reservation
table carries both directions, read by the guard tests and by the reserved-name
guard in `pkg/server/module_host.go` (`plugin-namespace`).

- Ours: `<project>.<name>` (`quicbaas.okta`). Every project name of ours is a
  reserved first component: a package whose id begins with one and whose
  signature is not our release signing key is refused.
- Outside: the publisher's verified domain reversed, plus a name
  (`com.example.billing`). The components before the last, reversed, are the
  DNS name the publisher certificate names.
- Every component of an id has the form of a domain component. In a proto
  package and every name derived from it, a hyphen of the id is written as an
  underscore.

| Surface | Reserved | Ours | Outside |
|---|---|---|---|
| Proto package | prefix `ext.` | `<id>.v1` | `ext.<id>.v1` |
| QUIC keys, MCP tools, default REST routes | MCP prefix `ext_` | Derived from the proto package | Derived from the proto package |
| Annotated REST paths | `/api/v1/ext/` | Never inside a built-in route or `/api/v1/ext/` | Under `/api/v1/ext/<id>/` |
| Permissions | resource prefix `ext.` | `ext.<id>.<resource>`, with an action | the same |
| Role | names beginning `ext.` | `ext.<id>`, holding exactly the granted permissions | the same |
| Stored data and keys | prefix `ext/` | `ext/<id>/` in the enabling tenant; the key ring of that prefix | the same |
| Descriptor namespaces | `sys-` and `ext-` | `sys-<name>` in the system tenant | `ext-<name>` |
| Kinds | — | API group `<id>`; a kind is writable in a tenant only while the plugin is enabled there, and its objects stay readable while it is disabled | the same |
| Repository | — | `plugin-<project>-<name>` | the publisher's |

A catalog shows the full id.

## 5. Signature chain

Images and packages have one verifier (row `pq-image-admission`). It calls
go-xkms for every signature, certificate and log proof below and holds no code
of its own for them.

- The publisher certificate names a DNS name and is issued only after a
  DNS-01 challenge for it, for a key held in a KMS backend or a hardware
  token (go-xkms `publisher-identity`). It chains to a root the admission
  policy names.
- The package's manifest digest is signed by the publisher's key. Layers and
  referrers are bound by digest, so one signature covers the package. The
  signature and the provenance verify through the same verifier as an image's
  (`pq-image-admission`, over go-xkms `package-signing`). The provenance may be
  signed under another trusted certificate than the package.
- Each release has a transparency-log entry; admission requires its inclusion
  proof (go-xkms `transparency-log`).
- The publisher is read from the signature: an outside id's domain equals the
  certificate's DNS name; an id of ours chains to our release signing key.
- No algorithm is fixed. The signature scheme and every digest algorithm are
  identified parameters inside what is signed, per the cryptographic agility
  contract. Defaults: a DSSE envelope over an in-toto statement, and SHA-256.
- A static set is verified against the publisher key pinned in the node's
  measured configuration.

## 6. Kinds a manifest declares

| Rule | Text |
|---|---|
| Schema | Structural and closed: every field typed, an unknown field refused; `spec` and `status`; generation and observed generation; conditions; finalizers |
| Schema language | A fixed, closed subset of JSON Schema 2020-12: the types; `properties` and `required`; `enum` and `const`; bounds on numbers, lengths and item counts; `pattern` in RE2 syntax, which matches in linear time; `format`, one of `date-time`, `date`, `duration`, `email`, `hostname`, `ipv4`, `ipv6`, `uri` and `uuid`; `items`; a map with typed values; `description` and `default`. Every object is closed and its schema says so: `additionalProperties` is `false`, or the schema of a map's values. No reference outside the document and no `anyOf`, `oneOf`, `not` or `if`. A keyword outside the subset refuses the package, naming it |
| Replace-only fields | `replaceOnly`: the fields of `spec`, as JSON Pointers, that an update may not change. The host refuses the change with a typed error that names the field. A path that is no field of the schema refuses the package |
| Writer class | Declared per kind: `descriptor` (declared state, signed, applied and pruned) or `api` (an object an API client manages). Objects a reconciler creates are `controller` with an owner reference |
| Versions | One stored version per kind. A new version is added beside the old one and the plugin migrates its objects as a job at upgrade, once the tenant has moved and the new version is healthy; an object of class `descriptor` moves when its writer applies it at the new version. Within a version a schema may only add: a new optional field is allowed, and every other change is refused at upgrade by comparing the two schemas |
| Serving | The host serves the kind; the plugin reconciles. No conversion and no admission code of the plugin is called |
| Quota | An object count per kind and per tenant |

## 7. Refusals at install

Each is a typed error naming the manifest field:

- the manifest fails its schema or carries an unknown field;
- a contract range the host does not serve;
- a method without a permission option, or a command naming no declared method;
- a name outside the plugin's namespaces of §4, a kind outside its group, or a
  kind's schema with a keyword outside the subset of §6;
- a reserved first component not signed by us, an outside id whose domain is not
  the certificate's DNS name, or `runs: in-process` on an id not ours;
- a descriptor reference that does not resolve in the package, a unit image
  not referenced by digest, or a front-end file missing from the hash list;
- a required dependency that is not installed, naming it;
- a signature that does not verify, a publisher the policy does not allow, a
  missing transparency-log proof, or provenance and SBOM below policy;
- an isolation class below the floor for the publisher class.

## 8. Versions and level

The manifest schema carries an `apiVersion` with a served-versions list, and
the `contract` range names the versions of go-qrdb `plugin-contract` the
plugin speaks. At version 1 of the platform the manifest schema, the package
format, the signature chain, the namespace rules of §4 and the schema
language of §6 are at level `stable`. Levels are listed in
SPEC row `public-surface-stability` and returned by the discovery verb.
