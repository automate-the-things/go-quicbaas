# Policy model

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

The one model every policy in the stack follows: what a policy document is,
who it applies to, and where it is enforced. SPEC row `service-policy` owns
it. go-trusted-platform's `workload-network-policy`, go-xkms's key-release and
issuance conditions and the service plane's launch admission are enforcement
points of this model and cite it. The design of the engine is in
[service-plane/architecture.md](../service-plane/architecture.md#service-policy).

## 1. Document

A policy is signed data. The types are `policy.Document` and
`policy.SignedDocument` in `pkg/policy`.

| Field | Type | Rule |
|---|---|---|
| `kind` | string | What the document decides. Each kind has one evaluator (§2) |
| `name` | string | 1 to 253 characters, no leading or trailing space; unique per kind in a tenant |
| `tenant` | string | Required. A document loaded for another tenant is refused (`ErrWrongTenant`) |
| `version` | integer | Rises with every change; a store write carries the version it read and is refused when stale |
| `spec` | JSON object | By kind. Validated by the kind's evaluator before the document is used |

`version` is the document's revision, not a schema version. A kind's spec
schema follows the stability rule of SPEC row `public-surface-stability`: from
the version 1 freeze a spec changes only by adding optional fields; an
incompatible change is a new kind name.

`SignedDocument` adds `key_id` and `signature`. No signature algorithm is
fixed: the scheme is that of the key `key_id` names, an identified parameter
negotiated per the cryptographic agility contract (go-xkms
`docs/crypto-agility/engineering.md`); a verifier refuses a scheme outside the tenant's
policy. When a scheme is retired, stored documents are re-signed through the
tenant key's rotation. The signed bytes are
`Document.Payload()`: the document as JSON with `spec` compacted. The tenant's
key signs through go-xkms (`policy.Signer`) and go-xkms verifies
(`policy.Verifier`). `Engine.Load` verifies the signature and validates the
spec; only a loaded document can be evaluated (`ErrNotLoaded`).

The policy key has a certificate, and a document is verified by it, on a node
that has no key service as on a member (plan [1686](../plans/1686.md)):

- The tenant's CA issues the certificate through go-xkms with the profile
  `document-signing`: extended key usage `id-kp-documentSigning` (RFC 9336) and
  no other, common name `policy-signing`, the tenant as the only organizational
  unit.
- A served document carries the certificate chain of each key that signed it.
- The verifier checks the chain to the tenant's anchor it holds, the usage, the
  name, that the organizational unit is the document's tenant, and then the
  signature. go-xkms's verification code checks the path and the signature.
- A document with a lower `version` than the node has seen is refused, and so is
  one that does not verify; the last verified one stays in force. After a
  restart the documents are verified again before use.

In a native descriptor a policy is the policy kind of the
[descriptor schema](../native-descriptor/engineering.md): its `metadata.name`
is the document name and its `spec` holds `kind`, `version` and `spec`.

## 2. Kinds

| Kind | Decides | Subject | Enforced at |
|---|---|---|---|
| `admission` | Whether an image may launch: signed, with provenance, listed in the reference values; the audited allow-unsigned exception | a launch | the node agent, before the container starts |
| `intake` | Whether a project's queue admits new work: `open` leaves the project's park state in charge, `closed` refuses new tasks and jobs. Named by the project ID. Documents put under `admission` before this kind existed are read for the same project when no `intake` document is stored, and decide the same way | a project | the agent service's task dispatch and job start |
| `sandbox` | The sandbox mode of a spawn | a spawn request | the orchestrator |
| `sandbox-network` | The container network mode of an agent sandbox | a spawn request | the orchestrator |
| `mount` | Which mounts a container may carry | a launch | the node agent |
| `trust` | The trust tier of a workload | a launch | the orchestrator |
| `communication` | Which agent roles may message which | an agent role | the orchestrator's message path |
| `role` | What a workload class may do | an agent role | the orchestrator |
| `lifecycle` | Lifecycle transitions | a task or agent | the orchestrator |
| `spend` | Spend caps | an account | the orchestrator, per turn |
| `workload-network` | Which units may exchange traffic (§4) | units, by selector | the network under the node: the node agent at every connection (`unit-network`), or the instance's port, by go-trusted-platform |
| `plugin-admission` | Whether a package may be installed and its units launched: allowed publishers or publisher classes, required provenance and SBOM, the minimum isolation class per publisher class, the capability ceiling and the allowed scope | a package | the extension host at install, the node agent at every launch |
| `process-unit` | What a unit of class `process` may have: its capabilities, seccomp profile, uid and gid, resource ceiling, the paths it sees, the node's network, and whether it may hand the agent processes to hold. A document of the system tenant only | a unit of class `process` | the node agent, before the process starts |
| `inspection` | Whether a workload's outbound TLS is inspected: the switch, its scope, the bypass list, the detection engines and the budgets ([traffic inspection](../traffic-inspection/engineering.md) §2). Off when no document exists | workloads, by plugin id or selector | whoever carries the workload's outbound connection: the host's egress path, or the network under the node |
| `plugin-grant` | The capabilities an installer granted a plugin, as the [capability grant](../plugin-capabilities/engineering.md) records them | a plugin instance | the extension host; its egress, mount and isolation parts through the kinds above |

`sandbox-network` and `workload-network` are different kinds: the first picks
a network mode for a sandbox, the second is traffic policy between units.

Platform API authorization is not a policy kind. It is go-qrdb's decision
point; the engine refuses a document whose kind names it (`ErrIAMKind`). The
host API permissions of a `plugin-grant` are therefore bound as a go-qrdb
role and decided there, never by this engine.

## 3. Subjects

A policy that applies to workloads names them in one of two ways, and no
other.

| Subject | Form | Matches |
|---|---|---|
| Service identity | The SPIFFE ID `spiffe://<trust domain>/svc/<name>.<namespace>`, naming a service of the document's tenant, or the issued spelling `spiffe://<trust domain>/tenant/<tenant>/svc/<name>.<namespace>` (`grants.SPIFFEID`), whose tenant must be the document's | Every instance of that service of the document's tenant: both spellings match the issued certificate URI. The identity is proven by the instance's certificate, never by a label |
| Selector | `{matchLabels, namespace}` | Every unit instance of the tenant whose labels contain every pair in `matchLabels` and, when `namespace` is set, that is in that namespace |

Rules:

- `matchLabels` is a map of label key to value; an empty map matches every
  unit of the namespace, or of the tenant when `namespace` is absent.
- Labels and namespace come from the instance record the service plane
  writes from the signed descriptor. A unit cannot set or change its own.
- A selector never crosses tenants. A peer outside the tenant is named by
  CIDR or, in an egress rule, by host name (§4).
- An attested attribute (platform class, processor generation, TCB level) is
  never a label. The platform class is a value from go-xkms's registry of
  evidence formats, not a closed list. It is written by go-xkms's Verifier from appraised evidence
  and read from the attestation result.

## 4. The `workload-network` kind

```json
{
  "selector": {"matchLabels": {"app": "api"}, "namespace": "default"},
  "ingress": [
    {"peers": [{"selector": {"matchLabels": {"app": "web"}}}],
     "ports": [{"protocol": "TCP", "port": 8443}]}
  ],
  "egress": [
    {"peers": [{"identity": "spiffe://tenant.example/svc/db.default"}],
     "ports": [{"protocol": "TCP", "port": 5432}]}
  ]
}
```

| Field | Type | Default | Validation |
|---|---|---|---|
| `selector` | selector (§3) | required | The units the document applies to |
| `ingress`, `egress` | list of rule | empty | An absent or empty direction allows nothing in that direction |
| rule `peers` | list of peer | required, not empty | A rule allows traffic with any listed peer |
| rule `ports` | list of port range | every port | Absent only: `null` or an empty list is refused. The default applies to a valid flow only: a flow port outside 1 to 65535 or a protocol other than `TCP` or `UDP` is refused |
| peer `selector` | selector (§3) | | Exactly one of `selector`, `identity`, `cidr`, `host` per peer |
| peer `identity` | SPIFFE ID of this tenant | | |
| peer `cidr` | IPv4 or IPv6 prefix | | Names a peer outside the tenant by address |
| peer `host` | A DNS name | | Egress only. Names an outside host by name; the enforcement point resolves it through go-xkms `validating-resolver` and checks the address (row `plugin-egress`). A network that cannot enforce it refuses the document at apply |
| peer `http` | `{methods, paths}` | every method and path | Only on a `host` peer. `methods` is a list of HTTP methods and `paths` a list of path prefixes. It is enforced where the connection is inspected, and it turns inspection on for that host ([traffic inspection](../traffic-inspection/engineering.md) §5) |
| port `protocol` | string | `TCP` | `TCP` or `UDP` |
| port `port`, `endPort` | integer | | 1 to 65535; `endPort` not below `port`; a single port when `endPort` is absent (a present `endPort`, `0` included, is validated) |

A default applies only to an absent field: `null` is refused for every field.
Every decision is bound to the verified document's tenant: the selected unit
and every selector or identity peer must be the tenant's.

Semantics:

1. **Default deny.** A unit accepts, in each direction, only what some
   document selecting it allows. A unit no document selects exchanges no
   traffic with other units.
2. **Union.** Documents add up: traffic is allowed when any document
   selecting the unit allows it. No document denies explicitly, so order and
   precedence do not exist.
3. **Both ends.** Traffic between two units of the tenant flows only when the
   sender's egress and the receiver's ingress both allow it.
4. **Stateful.** A rule allows a connection; the replies of an allowed
   connection are allowed.
5. **Attestation.** A port is open only for an instance whose launch is in an
   affirming attestation result; when the result stops being affirming the
   port closes whatever the documents say.
6. **Failure.** When the flows of a unit's policy cannot be installed, the
   unit's port is removed. A port is never left open without its policy.

## 5. Precedence across layers

- A tenant document can only tighten what the operator's configuration
  allows, as the `sandbox` kind does today.
- No Kubernetes object widens a policy. On the Kubernetes paths a
  NetworkPolicy object is translated into `workload-network` documents;
  Kubernetes RBAC governs only the tenant's Kubernetes API and cannot change
  launch, key-release or network policy.
- Platform API authorization is decided once, by go-qrdb.

## 6. Enforcement points

| Decision | Enforced by | Repository | Reads |
|---|---|---|---|
| A container may start | the node agent's launch admission | go-quicbaas (`measured-launch`) | `admission`, `mount`, `trust` documents; the cluster manifest |
| A key or secret is released; a certificate is issued | the Verifier and the key policy's release condition | go-xkms (`attested-key-release`, `attested-workload-identity`) | the key policy; the attestation result. Per the evidence and key-release protocol (go-xkms `docs/attested-key-release/engineering.md`) |
| A unit opens or accepts a connection, on a node with no platform | the node agent's connection path, at both ends | go-quicbaas (`unit-network`) | `workload-network` documents and instance records |
| A unit's port carries a packet, on a node with the platform | OpenFlow at the instance's port | go-trusted-platform (`workload-network-policy`) | `workload-network` documents and instance records, through `sdk/go` |
| The host holds a plugin's port open to clients outside the platform | the host's listener | go-quicbaas (`plugin-ingress`) | the package's `workload-network` document in the system tenant ([extension host](../plugin-host/engineering.md) §11) |
| An HTTP request reaches a workload that has no authorization of its own | the platform's reverse proxy | go-trusted-platform | the caller's service identity |
| A platform API call is allowed | the RBAC and ABAC decision point | go-qrdb | roles and policies in go-qrdb |

go-quicbaas signs, stores, verifies and serves every policy document. It
enforces launch admission in the node agent. The `workload-network` kind is
enforced by the network under the node: the node agent's connection path on a
node with no platform, go-trusted-platform's SDN on a node with it, never
both. A document with a rule the network under the node cannot enforce is
refused at apply with a typed error naming the rule; none is stored
unenforced. go-trusted-platform keeps no policy store of its own.

## 7. What the platform reads

Served on every transport and re-exported in `sdk/go`:

| Verb | Returns |
|---|---|
| `ListWorkloadNetworkPolicies(tenant)` | Every `workload-network` document of the tenant, verified, with its version |
| `WatchWorkloadNetworkPolicies(tenant)` | An ordered stream of puts and deletes from a version |
| The instance list and watch of the service plane | For each instance: labels, namespace, identity, address, node and attestation-result reference (the instance record of the [descriptor schema](../native-descriptor/engineering.md)) |

A consumer compiles from verified documents only; the service returns no
document whose signature it has not verified.

## 8. Errors

The engine's errors (`pkg/policy`), each wrapped with the document's kind and
name:

| Error | When |
|---|---|
| `ErrUnsigned`, `ErrBadSignature` | The document has no signature, or it does not verify |
| `ErrWrongTenant`, `ErrTenantRequired` | The document belongs to another tenant, or names none |
| `ErrUnknownKind` | No evaluator is registered for the kind |
| `ErrIAMKind` | The kind names an IAM decision |
| `ErrInvalidDoc`, `ErrInvalidSpec` | The envelope or the spec fails validation |
| `ErrNotLoaded` | A document is evaluated without `Engine.Load` |
| `ErrNoVerifier`, `ErrNoSigner` | The engine or the caller has no go-xkms verifier or signer |

Every path fails closed: a document that cannot be verified or validated
decides nothing, and the decision it would have made is a deny.

## 9. The `plugin-admission` kind

A document says which plugin packages the platform admits. Its fields are
those of the [capability grant](../plugin-capabilities/engineering.md) §7. A
field left out takes the value of the built-in default, so `{}` is the
built-in default. An unknown field, a `null`, an empty value and a name
written twice are refused.

| Field | Value | Left out |
|---|---|---|
| `publishers` | `classes` (`ours`, `verified`, `outside`), `certificates` and `roots` (one PEM certificate per entry). A package passes by its class or its certificate; one that is not ours must also chain to a listed root | `ours` only |
| `transparency` | `required` or `optional`: the transparency-log entry | `required` |
| `provenance` | `level`, 0 to 3; 0 admits a package without provenance | level 1 |
| `sbom` | `required` or `optional` | `optional` |
| `isolation` | The lowest class per publisher class: `container`, `vm` or `confidential-vm` | `container` |
| `scope` | A list of `system` and `tenant` | both |
| `tenancy` | `tenant`, or `shared` to allow both | `tenant` |
| `ceiling` | `permissions` (`resource:action`), `devices` (paths below `/dev`), `mounts` (`path`, `mode` `ro` or `rw`) | no ceiling stated |
| `egress` | `allow` (`host`, `port`), `privateRanges` (CIDR), `deny` (hosts). A host is a DNS name, or `*.` and one | none stated |
| `inspection` | `mode` (`required` or `optional`), `bypass` (hosts) | none stated |
| `conformance` | `results` (`release-pipeline`, `operator`), `suites` (versions, `v1.2.0`). A publisher's own result never counts | none stated |
| `providers` | `class`, and `custody` `provider-envelope` for `secret-store`. `key-store`, `seal-strategy`, `verifier-format` and `storage` are refused | none stated |
| `attestation` | `required` or `optional` | none stated |
| `launchSet` | Plugin IDs | none stated |

A document raises an isolation floor and never lowers one:

- `container` is the lowest class for every publisher, ours included.
- A plugin of scope `system` from any other publisher, verified or not, needs
  `confidential-vm` on shared nodes, whatever the document says. Nodes count
  as shared unless they are stated to be dedicated.
- The class a package states must be the one its units run in. A unit of class
  `process` is refused, and so is a package that states no unit. `container`
  is a container unit of isolation class `node` or stronger. A unit template
  names no plain VM, so `vm` and `confidential-vm` both need units of
  isolation class `confidential-vm`.

The evaluator (`pkg/policy/pluginadmission`) decides the first seven rows. The
others are validated and kept in the signed document; it does not decide them.
It decides on the facts of a verified package and verifies no signature.

With no document written the built-in default decides: only a package of ours
is admitted, with a transparency-log entry and provenance, at the isolation
floor. A package is ours when its signature verified under a key of the
build's anchor file, `pkg/policy/pluginadmission/anchor.pem`. No
configuration and no document adds a key to it. It holds two keys while the
release key changes. It holds none yet, so a build admits nothing by default.

```json
{
  "publishers": {"classes": ["ours"]},
  "provenance": {"level": 2},
  "sbom": "required",
  "isolation": {"ours": "vm"}
}
```
