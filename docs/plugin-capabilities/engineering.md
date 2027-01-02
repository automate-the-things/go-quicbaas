# Capability grant

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned: no plugin is granted anything on main yet. What the contract builds on is under [On main](#on-main).

What a plugin may ask for, who approves it, how the approval is bound, and the
isolation a publisher class needs. Rows `plugin-capabilities`,
`plugin-call-context`, `plugin-data`, `plugin-secrets`, `plugin-egress`,
`plugin-admission` and `plugin-revocation` cite it and do not restate it.

Related contracts: the plugin manifest
([plugin-manifest/engineering.md](../plugin-manifest/engineering.md)); the
extension host and call context
([plugin-host/engineering.md](../plugin-host/engineering.md)); the policy
model ([service-policy/engineering.md](../service-policy/engineering.md)); the
cryptographic agility contract (planned in [go-xkms](https://github.com/jeremyhahn/go-xkms)).

## On main

- `pkg/policy` stores and verifies signed policy documents, the kinds
  `workload-network`, `mount` and `admission` of §4 and `plugin-admission` of
  §7 among them. No install or launch reads a `plugin-admission` document yet.
  It has no kind `plugin-grant` or `inspection`.
- `pkg/pluginingress/approval` opens a port on the host's listener only when a
  signed `workload-network` document of the system tenant lists it. The server
  does not use it yet.
- `pkg/systemunits` derives the role `ext.quicbaas.<name>` of each first-party
  unit and can store it. The server does not call it yet.
- The container runtime of the `container` class exists
  (`internal/containerruntime`) and starts no plugin.

## 1. Model

- Capability-based and default deny. A plugin holds nothing its manifest did
  not request and nothing that was not approved.
- Install and enable are separate acts. An operator installs a package into
  the deployment; admission (§7) decides it. A tenant administrator enables
  an installed plugin for their tenant and approves its permission list, and
  can disable it for that tenant at any time.
- A plugin of scope `system` is granted by the operator. It acts inside a
  tenant only on that tenant's delegation, which the tenant can narrow and
  revoke.
- A unit placed one per node ([manifest](../plugin-manifest/engineering.md)
  §3) is scope `system` only and is granted by the operator: a tenant cannot
  enable code onto every node. The operator's grant may narrow the unit's
  node selector, never widen it. The floors of §6 hold.
- Every request is shown in full to the one who approves it before anything
  runs.
- Tenants are go-qrdb's tenants. The host keeps no tenant model of its own.

## 2. Request

The manifest's `permissions`, `egress`, `secrets`, `requests`, `isolation`,
`tenancy` and `units` fields name what the plugin asks for
([manifest](../plugin-manifest/engineering.md) §3):

| Class | Named as | Default when not requested | Approved by |
|---|---|---|---|
| Host API permissions | `resource:action`, in the permission vocabulary of the stack | none | tenant administrator at enable; operator for scope `system` |
| Own permissions | `ext.<id>.<resource>:<action>`, defined by the plugin for its methods | none; registered at install | operator at install |
| Data | the plugin's own prefix `ext/<id>/` | that prefix only; there is no request for any other prefix | implied by enable |
| Core data | a host API permission that reads or writes it | none | as host API permissions |
| Key ring | the tenant's key ring `ext/<id>/` | none | tenant administrator at enable |
| Secrets | handles, by name, each with its use, send or sign | none | tenant administrator, by binding a stored secret the binder is allowed to read |
| Egress | host and port; the host exact or a pattern | none: default deny | operator at install; under a pattern the tenant administrator names the hosts at enable |
| Devices | device classes | none | operator at install |
| Mounts | paths and modes | none | operator at install |
| Isolation | a minimum isolation class | the floor of §6 | operator; never below the floor |
| Tenancy | `tenancy: shared` | one instance per enabling tenant | operator policy, and then the tenant administrator, by name at enable; a strict tenant never shares |
| Placement | a unit's `scale.perNode`: one instance per node matching a node selector | a service | operator, for scope `system` only; the grant may narrow the node selector, never widen it |

## 3. Grant record

Each enable writes one grant record: by the tenant administrator for scope
`tenant`, by the operator for scope `system`. The record is a policy document
of kind `plugin-grant` ([policy model](../service-policy/engineering.md) §1,
§2): stored, signed and audited, and verified on load like every other. Only
an enable writes one: the policy document verbs read a grant and refuse to
write it.

| Field | Holds |
|---|---|
| plugin | The plugin id and the package digest the request was shown for |
| scope, tenant | `system`, or the enabling tenant |
| capabilities | The approved subset, by the classes of §2. For egress under a pattern, the hosts the tenant named. For each secret handle, the binding: the secret's path and field, and its use |
| isolation | The class the instance runs in: the manifest's minimum, raised by the operator or by the admission floor |
| tenancy | `tenant`, or `shared` where the operator's policy allows it and the tenant administrator consented; `tenant` where nothing was said |
| placement | For a unit placed one per node, the node selector granted: the manifest's or a narrower one |
| grantor | The subject that approved, and the time |
| signature | The signature of the tenant's key over the record, made through go-xkms; for scope `system`, the system tenant's key. The record names the grantor; the grantor does not sign it |

- No algorithm is fixed: the record's signature scheme is an identified
  parameter inside what is signed, per the cryptographic agility contract;
  default envelope: DSSE.
- A grant covers every installed version whose request lies inside it. A
  version that asks for more waits for a new approval by whoever approved
  that class; until then it is not served to that tenant, and the earlier
  version keeps serving it. An upgrade moves every tenant whose grant covers
  the new version, and the operator may set a date after which the earlier
  version is removed (row `plugin-lifecycle`).
- A node checks a grant with the anchors it already holds and no call to the
  control plane.

## 4. Binding

| Part of the grant | Bound as | Decided by |
|---|---|---|
| Host API and own permissions | The role `ext.<id>` holding exactly the approved permissions, bound to the plugin's service principal: a record of kind service in the enabling tenant, managed by the plugin host, to which nobody else binds a role (`service-principals`) | go-qrdb's decision point (go-qrdb `permission-namespaces`, `service-principals`) |
| Acting inside a tenant (scope `system`) | That tenant's delegation to the plugin's principal: it only narrows, the tenant revokes it, and calls land in the tenant's audit trail | go-qrdb `delegation-principals`, `tenant-delegation` |
| Data | The role confined to the prefix `ext/<id>/` in the enabling tenant's store and object storage | go-qrdb `namespace-scoped-grants` |
| Key ring | Keys under `ext/<id>/` in the tenant's key ring, usable only by the plugin's principal | go-xkms `key-ring-namespaces` |
| Secrets | A binding in the grant record; the plugin holds the handle. A secret bound for sign is a key in the plugin's key ring that cannot be exported | a control-plane member ([extension host](../plugin-host/engineering.md) §10); go-xkms `key-ring-namespaces` for sign |
| Egress, the ports the host listens on, mounts, devices, isolation class | Signed policy documents of the kinds `workload-network`, `mount` and `admission`, and the unit template's isolation class; default deny | the policy engine (`service-policy`), at its enforcement points |

- A plugin has no call that writes a role, a grant or a delegation.
- The plugin's permissions are decided and audited as every other permission
  is, with the ordinary rate limits. A role holds one only by a grant that
  names its resource; a wildcard over every resource does not cover it
  (go-qrdb `permission-namespaces`). Platform authorization is not a policy kind, and there is
  no second authorization engine.
- An in-process plugin calls under its own service principal and is held to
  its grant in the same way.
- Revoking the role, the delegation or a policy document refuses the next
  call or launch.

## 5. Acting for a caller

- A call the host forwards to a plugin carries a call context
  ([extension host](../plugin-host/engineering.md) §5).
- A host API call the plugin makes with that context passes only when the
  plugin's grant and the caller's own permissions both allow it. The host
  resolves the caller's permissions itself.
- A call on a tenant handle runs with the grant alone, in that tenant, and is
  audited as the plugin's own act. A handle is issued only while that
  tenant's enablement stands.
- Both principals are in every audit record.

## 6. Publisher classes and isolation floors

| Publisher class | Who |
|---|---|
| Ours | Signed by our release key; id `<project>.<name>` |
| Verified | An outside publisher whose identity is proven by certificate, whose account was admitted with a hardware authenticator, and whose package has a conformance result that counts under the admission policy (`plugin-conformance`) |
| Any outside | A publisher certificate for a DNS name the publisher controls (go-xkms `publisher-identity`) |

Floors, defaults an operator's policy may raise and never lowers:

- `container` for every publisher, ours included. No plugin runs as a bare
  process.
- `confidential-vm` for an outside publisher's plugin of scope `system` on
  shared nodes.

The plugin declares a minimum; the operator may raise it. Verified status
states who the publisher is, never that the code is safe.

What each class shares with the node:

| Class | Supplied by | Shares | Worst case |
|---|---|---|---|
| `container` | go-quicbaas, on its own container runtime (`internal/containerruntime`) | The kernel, behind namespaces, seccomp and no network interface | Its grant; a kernel defect gives it the node |
| `vm` | go-trusted-platform `plugin-unit-isolation` | The hypervisor interface | Its grant; a hypervisor defect gives it the node |
| `confidential-vm` | go-trusted-platform `plugin-unit-isolation` | The hypervisor interface | Its grant; its own memory is closed to the host |

- In every class a plugin's worst case through the API is its grant.
- An in-process plugin is ours only, comes from the lock file and has no
  isolation class; review and an import guard hold it
  ([manifest](../plugin-manifest/engineering.md) §1).

## 7. Admission policy

The `plugin-admission` policy kind decides whether a package may be installed
and whether its units may launch; it is evaluated at install and at every
launch. Admission is the operator's act. Each refusal is typed.

| Field | Decides |
|---|---|
| publishers | Allowed publishers, by certificate or by class, and the roots their chains end in |
| transparency | Nothing to choose: the release must be in the transparency log (go-xkms `transparency-log`), and no document waives it |
| provenance, SBOM | The provenance level and whether an SBOM is required |
| isolation | The floor per publisher class (§6), raised only |
| ceiling | The capabilities no grant may exceed |
| scope | Whether `system`, `tenant` or both are allowed |
| tenancy | Whether `tenancy: shared` is allowed |
| egress | The hosts and ports approved for the package, exact or by pattern: the ceiling for what a tenant may name. Optionally the private address ranges the package may reach; without one a private address is refused. Optionally a deny list of hosts, which wins over every allow |
| inspection | Whether outbound traffic must be inspected for the deployment, and the operator's bypass list; a tenant's `inspection` document only tightens ([traffic inspection](../traffic-inspection/engineering.md) §2) |
| conformance | Whose conformance results count, and which versions of the suite. By default: for a package of ours, the run in our release pipeline; for an outside publisher's, the operator's own run at install. A publisher's own result is its claim and never counts |
| providers | A package that provides a provider point is admitted only from a verified publisher and with a counted result of that class's suite; a secret-store provider only with custody class `provider-envelope`; a key-store, seal-strategy, verifier-format or storage provider never (`plugin-providers`) |
| telemetry | The telemetry an instance may send a second and the metric series it may hold; by default 1 MiB and 2000 (`plugin-observability`) |
| attestation | Whether instances must run on an attested node; a tenant's policy may require it for every plugin it enables |
| launch set | Optionally, the set of plugins that may have launched on a node since boot; a key-release policy may require it |

Every plugin unit launch is in the node measurement log with the package
digest and the manifest digest (`measured-launch`).

- With no `plugin-admission` document written, packages of ours only are
  admitted: signed by our release key, with a transparency-log entry and
  provenance, at the isolation floor. The anchor for "ours" is fixed in the
  build.
- A node that is cut off from every control-plane member restarts what it
  was already running and launches nothing else. When it reaches a member
  again it applies the deny list and the holds of §8 before any launch, and
  stops what they deny.

## 8. Revocation

- A signed deny list in the store, the policy kind `plugin-deny-list` of the
  system tenant, names publisher certificates, package digests and version
  ranges. An entry refuses every package it names, whenever it was signed,
  and a document that drops a standing entry is refused. A revoked publisher certificate refuses every
  package it signed from that time (go-xkms `publisher-identity`).
- The node agent refuses a denied launch, a running instance is stopped by
  policy, and the host stops serving its surface at once.
- Disabling a plugin for the whole deployment is a hold. The plugin is a
  kind of target of go-qrdb `holds`; the operator's verb places a hold with a
  source and a typed reason, and only that source lifts it. A held plugin
  answers `extension disabled` everywhere, its instances stop and its data
  stays. The deny list above is a revocation and is not lifted.
- A tenant can always disable a plugin in its own tenant. Its surface then
  answers `extension disabled` for that tenant, no tenant handle is issued,
  and its data stays until the tenant removes the plugin (`plugin-data`).

## 9. Quotas

cgroup limits from the unit template; API rate limits per plugin principal;
storage, key and object quotas per prefix; object counts per kind.

## 10. Level

At version 1 of the platform the grant record, the `plugin-admission` and
`plugin-grant` policy kinds and the permission vocabulary a manifest requests
are at level `stable` (SPEC row `public-surface-stability`).
