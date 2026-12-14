# Plugin manifest and package

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

What a plugin is, what its package holds, the fields of its manifest and the
names it may use. Rows `plugin-manifest`, `plugin-namespace`, `static-units`,
`system-units`, `plugin-kinds`, `plugin-lifecycle` and `plugin-admission`
cite it and do not restate it. go-trusted-platform's plugin rows use the same
manifest; there is no second one.

Related contracts: the extension host and call context
([plugin-host/engineering.md](../plugin-host/engineering.md)); the capability
grant ([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md));
the unit and native descriptor schema
([native-descriptor/engineering.md](../native-descriptor/engineering.md));
the policy model ([service-policy/engineering.md](../service-policy/engineering.md));
the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`).

## 1. What a plugin is

A plugin is a **signed package**: a manifest, one or more service descriptors
(the unit templates of the native descriptor schema), the policy documents it
needs and the schemas of the kinds it adds.

- Its code runs only as units, out of process. Nothing is loaded into a
  daemon: no shared object, no compiled-in third-party module, no in-process
  sandbox.
- It reaches the host through the SDK client on its unit's host socket, under
  its own workload identity (`spiffe://<tenant>/svc/<name>.<namespace>`,
  issued on evidence as any unit's is).
- The host reaches it through the extension host, which proxies the contracts
  the manifest declares. A plugin has no listener a caller can reach.
- A managed service and a plugin are one concept. The manifest's `provides`
  list declares one or both roles:

| Role | What it is |
|---|---|
| Service | Something a tenant consumes: an API under the plugin's namespace, declarative kinds, a published offering |
| Extension | An implementation of a host extension point: a provider, MCP tools, a command table, a console panel, a network function |

- go-quicbaas's and go-trusted-platform's own services outside the core are
  plugins whose publisher is the first-party publisher, on the same path
  (row `system-units`).
- A plain tenant workload is a service descriptor with no plugin manifest: it
  gets no extension point and no grant beyond its role.

## 2. Package

A package is one OCI artifact in the platform registry (row `oci-registry`).

| Part | Carried as |
|---|---|
| The manifest (§3) | The artifact's configuration |
| Service descriptors, policy documents, kind schemas | Layers |
| Unit images | Referenced by digest, never by tag |
| SBOM and provenance | OCI referrers of the package |

Layers may be encrypted as images are (row `image-encryption`) and the package
is pulled inside the guest as any image is. A static set in a node package is
the same manifest and the same descriptors, read from the node image instead
of the registry (native descriptor schema §7a).

## 3. Manifest

The manifest is a native descriptor: the envelope of the native descriptor
schema §1, a closed schema, an unknown field refused. Its kind name and API
group are assigned with the other built-in kinds. Fields by meaning:

| Field | Holds | Rule |
|---|---|---|
| identity | The plugin id, the version, the publisher key reference | The id is `<name>.<publisher domain>`: `<name>` a DNS label, the domain one the publisher's certificate names. The version is a semantic version |
| host | Each host contract the plugin needs, with a version range | The host refuses a range it does not serve, with a typed error naming the contract and the versions |
| units | References to the service descriptors in the package; the minimum isolation class | Every reference resolves inside the package; the class is a value of the unit template's `isolationClass` or `class` |
| scope | `system` or `tenant` | `system`: one install serves the deployment and runs in the system tenant. `tenant`: one instance per enabling tenant, in that tenant |
| provides | The extension points implemented, each with its contract version; kinds with their schemas and writer class; gRPC services, routes, MCP tools, commands and panels | Every method, route, tool and command names the permission it requires of a caller; one without a permission is refused at install |
| requests | Capabilities: host API permissions, data scopes, a key ring, egress peers and ports, devices, mounts | The [capability grant](../plugin-capabilities/engineering.md) §2. Nothing is held that is not requested |
| configuration | A schema for the plugin's configuration document | Closed schema; secrets only by reference |
| data | What the plugin stores, its export format, its retention on uninstall | Read by export and uninstall (row `plugin-lifecycle`) |
| metering | The usage dimensions the plugin reports | A dimension not declared is refused (row `plugin-metering`) |
| supply chain | References to the SBOM and the provenance | Checked by admission policy (row `plugin-admission`) |

A gRPC service is declared as a descriptor set whose every method carries the
permission option the built-in services carry; the host reads the one
declaration for every transport.

## 4. Namespaces

Every name a plugin adds lies inside a namespace derived from its plugin id,
and no built-in name lies inside a reserved plugin namespace. Row
`plugin-namespace` guards both directions.

| Surface | Reserved for plugins | A plugin's own |
|---|---|---|
| REST routes | `/api/v1/ext/` | `/api/v1/ext/<plugin id>/` |
| gRPC packages | prefix `ext.` | `ext.<plugin id, labels reversed>.` |
| MCP tools | prefix `ext_` | `ext_<plugin id, dots and dashes as underscores>_` |
| Permissions | resource prefix `ext.` | resource `ext.<plugin id>.<resource>`, with an action |
| Storage (key-value, collections, time series, vectors, objects) | prefix `ext/` | `ext/<plugin id>/` in the enabling tenant |
| Keys | prefix `ext/` | the key ring `ext/<plugin id>/` in the enabling tenant |
| Descriptor namespaces | prefixes `sys-` and `ext-` | `ext-<name>` for a third party's instances; `sys-<name>` for a first-party service in the system tenant |
| Kinds | — | The API group is the publisher's domain; a kind exists in a tenant only while the plugin is enabled there |
| Role | names beginning `ext.` | `ext.<plugin id>`, holding exactly the granted permissions |

The first-party publisher's names and the network's names are reserved plugin
ids. A catalog shows the full id.

## 5. Signature chain

- The manifest's digest is signed by the publisher key. The package's layers
  and referrers are bound by digest in the manifest, so one signature covers
  the package.
- The publisher key is certified by a publisher certificate for the DNS name
  in the plugin id (go-xkms `publisher-identity`), chained to a root the
  deployment's admission policy names.
- Each release is an entry in go-xkms's transparency log; admission requires
  the inclusion proof (go-xkms `package-signing`).
- No algorithm is fixed here. The signature scheme and every digest algorithm
  are identified parameters inside what is signed, negotiated per the
  cryptographic agility contract; a verifier never accepts a scheme outside
  the deployment's policy. Defaults: a DSSE envelope over an in-toto
  statement, the form image provenance uses, and SHA-256 digests.
- First party: the release signing key. A static set is verified against the
  publisher key pinned in the node's measured configuration.

## 6. Kinds a manifest declares

| Rule | Text |
|---|---|
| Schema | Structural and closed: every field typed, an unknown field refused; `spec` and `status`; generation and observed generation; conditions; finalizers |
| Writer class | Declared per kind: `descriptor` (declared state, signed, applied and pruned) or `api` (an object an API client manages). Objects a reconciler creates are `controller` with an owner reference |
| Versions | One stored version per kind. A new version is added beside the old one and the plugin migrates its objects as a job at upgrade. Within a version a schema may only add |
| Serving | The host serves the kind; the plugin reconciles. No conversion and no admission code of the plugin is called |
| Quota | An object count per kind and per tenant |

## 7. Refusals at install

Each is a typed error naming the manifest field:

- the manifest fails its schema, or carries an unknown field;
- a host contract range the host does not serve;
- a method, route, tool or command without a permission;
- a name outside the plugin's namespaces of §4, or a kind outside its group;
- a descriptor reference that does not resolve in the package, or a unit
  image not referenced by digest;
- a signature that does not verify, a publisher the admission policy does not
  allow, or a missing transparency-log proof.

## 8. Versions and level

The manifest schema carries an `apiVersion` with a served-versions list, as
every descriptor does. At version 1 of the platform it is at level `preview`:
built, tested and shipped, and free to change in a minor release with the
change stated in the release notes. The namespace rules of §4 are `stable`.
Levels are listed in SPEC row `public-surface-stability` and returned by the
discovery verb.
