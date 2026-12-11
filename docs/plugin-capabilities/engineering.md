# Capability grant

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

What a plugin may ask for, what an installer grants, how the grant is bound,
and the isolation a publisher class needs. Rows `plugin-capabilities`,
`plugin-call-context`, `plugin-data`, `plugin-admission` and
`plugin-revocation` cite it and do not restate it.

Related contracts: the plugin manifest
([plugin-manifest/engineering.md](../plugin-manifest/engineering.md)); the
extension host and call context
([plugin-host/engineering.md](../plugin-host/engineering.md)); the policy
model ([service-policy/engineering.md](../service-policy/engineering.md)); the
cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`).

## 1. Model

Capability-based and default deny. A plugin holds nothing it did not request
in its manifest, and nothing the installer did not grant. The grant is shown
to the installer in full before anything runs.

## 2. Request

The manifest's `requests` names capabilities of these classes:

| Class | Named as | Default when not requested |
|---|---|---|
| Host API permissions | `resource:action`, in the permission vocabulary of the stack | none |
| Data scopes | storage namespaces | the plugin's own namespaces only; any other namespace is named |
| Key ring | the plugin's key ring | none |
| Network egress | peers and ports | none: default deny |
| Devices | device classes | none |
| Mounts | paths and modes | none |
| Isolation | a minimum isolation class | the floor of §6 |

## 3. Grant record

The installer grants a subset of the request: the operator for scope
`system`, a tenant administrator for scope `tenant`. The grant is one stored
record, signed and audited:

| Field | Holds |
|---|---|
| plugin | The plugin id and the package digest the grant was shown for |
| scope, tenant | `system`, or the enabling tenant |
| capabilities | The granted subset, by the classes of §2 |
| isolation | The isolation class the instance runs in: the manifest's minimum, raised by the installer or by the admission floor |
| grantor | The subject that granted, and the time |
| signature | The grantor's signature over the record |

No algorithm is fixed: the record's signature scheme is an identified
parameter inside what is signed, per the cryptographic agility contract;
default envelope: DSSE. A wider request in a new version needs a new grant;
the upgrade waits for it.

## 4. Binding

| Part of the grant | Bound as | Decided by |
|---|---|---|
| Host API permissions | A role `ext.<plugin id>` holding exactly the granted permissions, bound to the plugin's workload identity | go-qrdb's decision point. Platform authorization is not a policy kind |
| Acting inside another tenant (scope `system`) | That tenant's delegation to the plugin's principal: the scope only narrows, the tenant revokes it, and calls land in the tenant's audit trail | go-qrdb (`delegation-principals`) |
| Data scopes | The role's permissions confined to the named namespaces | go-qrdb (`namespace-scoped-grants`) |
| Key ring | Keys under the plugin's prefix, usable only by its identity | go-xkms (`key-ring-namespaces`) |
| Egress, mounts, devices, isolation class | Signed policy documents of the kinds `workload-network`, `mount` and `admission`, and the unit template's isolation class | the policy engine, at its enforcement points |

Revoking the role, the delegation or a policy document refuses the next call
or launch.

## 5. Acting for a caller

A call the host proxies to a plugin carries a call context
([extension host](../plugin-host/engineering.md) §5). A host API call the
plugin makes with that context is authorized with the **intersection** of the
plugin's grant and the caller's permissions, which the host resolves itself.
A call without a context runs with the grant alone and is audited as the
plugin's own act. Both principals are in every audit record.

## 6. Publisher classes and isolation floors

| Publisher class | Who | Floor |
|---|---|---|
| First party | The release signing key | `process` |
| Verified | An identity proven by certificate, an account admitted with a hardware authenticator, and a passed conformance run | `container` on the installer's own nodes; `process` only by explicit operator policy and never on a node that hosts another party's workloads |
| Any | A publisher certificate for a DNS name the publisher controls | `container` on the installer's own nodes |
| Any third party, scope `system` on shared nodes; any hosted offering | — | `confidential-vm` |

The plugin declares a minimum; the installer may raise it; the admission
policy (`plugin-admission` kind) sets the floor per publisher class. Verified
status states who the publisher is, never that the code is safe.

What each class shares with the node:

| Class | Shares | Worst case |
|---|---|---|
| `process` | The kernel, and the host network namespace when its policy says so | Its grant; a kernel defect gives it the node |
| `container` | The kernel, behind namespaces, seccomp and a default-deny port | Its grant; a kernel defect gives it the node |
| `confidential-vm` | Nothing but the hypervisor interface | Its grant; its own memory is closed to the host |

In every class a plugin's worst case through the API is its grant.

## 7. Admission policy

The `plugin-admission` policy kind decides whether a package may be installed
and whether its units may launch; it is evaluated at install and at every
launch.

| Field | Decides |
|---|---|
| publishers | Allowed publishers, by certificate or by class, and the roots their chains end in |
| provenance, SBOM | The provenance level and whether an SBOM is required |
| isolation | The minimum isolation class per publisher class |
| ceiling | The capabilities no grant may exceed |
| scope | Whether `system`, `tenant` or both are allowed |
| launch set | Optionally, the set of plugins that may have launched on a node since boot; a key-release policy may require it |

## 8. Revocation

A signed deny list in the store names publisher certificates, package digests
and version ranges. The node agent refuses a denied launch, a running
instance is stopped by policy, and the extension host stops proxying at once.
One verb disables a plugin fleet-wide, for the operator; a tenant can always
disable a plugin in its own tenant.

## 9. Quotas

cgroup limits from the unit template; API rate limits per plugin identity;
storage, key and object quotas per namespace; object counts per kind.

## 10. Level

At version 1 of the platform the grant record and the `plugin-admission` and
`plugin-grant` policy kinds are at level `preview`; the permission vocabulary
a manifest requests is `stable` (SPEC row `public-surface-stability`).
