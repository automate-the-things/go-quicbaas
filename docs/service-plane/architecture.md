# Trusted service plane: architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Built in part. Everything marked *planned* has no code yet; the rest is on
> main. The SPEC rows are `container-runtime`, `services`, `oci-registry`,
> `measured-launch` and `service-policy` ([SPEC.md](../SPEC.md)).

The trusted service plane runs signed, measured services on fleet nodes. It
has one container runtime, one service manifest with lifecycle verbs, one
rollout controller, one OCI registry, measured launch with default deny, and
one policy engine.

Code that belongs to a lower layer is consumed through that project's
`sdk/go`. Package names are this repo's: `internal/containerruntime`,
`pkg/serviceplane`, `pkg/ociregistry`, `pkg/policy`, and the Verifier in
`pkg/service`.

## Container runtime

The container runtime is `internal/containerruntime`, internal to this module
and not a public API. It works in the process of the fleet node agent, on
three libraries:

- `go.podman.io/image/v5` for pull, copy and the signature policy;
- `go.podman.io/storage` for layer unpack;
- runc `libcontainer` for create, start, kill and delete.

The agent registers it, but no `--container-runtime` value selects it and `auto`
never takes it. Container jobs run on `orchestration.ExecContainerRuntime`, which
calls the Docker or Podman command that `--container-runtime` selects. What each
does today is in
[agent-fleet: Container runtime](../agent-fleet/architecture.md#container-runtime).

**Where it runs.** The agent is built with cgo for libcontainer's `nsenter`
init step. quicbaasd stays `CGO_ENABLED=0` and drives the agent over the
platform transports with mTLS. The Go FIPS 140-3 module is pure Go, so the
agent's cgo build does not affect it, and `nsenter` links no crypto.

### Planned runtime work

Plan: [docs/plans/1682.md](../plans/1682.md).

**One runtime.** Whether `ExecContainerRuntime`, the Docker and Podman
selector and every call to a host container command end, once the agent runs
units and sessions on this runtime and carries their connections
(`unit-network`), is the project owner's decision (row
`exec-runtime-removal`).

**Sandbox first.** The runtime creates a sandbox, then containers that join
it. A sandbox holds:

- its network, IPC and UTS namespaces, kept open by the agent as pinned
  namespace files, with no holder process;
- its cgroup parent: each container's cgroup is a child of it, so limits and
  kill apply to the unit as well as to the container;
- one `/dev/shm`, bound into every container of the sandbox;
- its hostname, DNS settings, ports and network mode.

The pid and mount namespaces stay per container. A sandbox holds every
container of its unit (`unit-composition`). A measured launch stays per
container and its record names the sandbox.

**Sandbox network.** The runtime contains no network code. A sandbox's network
namespace is attached through one seam, declared in `pkg/orchestration` and
re-exported in `sdk/go`:

```go
type SandboxNetworkAttacher interface {
    Attach(ctx context.Context, net SandboxNet) (Attachment, error)
    Detach(ctx context.Context, sandboxID string) error
}
```

`SandboxNet` carries the namespace path, the tenant, the namespace, the unit's
labels and its identity; `Attachment` carries the address, gateway, routes and
MAC. go-trusted-platform implements the seam on its SDN and supplies it to the
agent at startup, as it supplies `HostTPM`. With no attacher supplied a sandbox
has loopback only, and any other network request is refused with a typed error.

**Default network path.** On a node with no attacher the node agent carries a
unit's connections (row `unit-network`). A service's name resolves inside the
unit to a loopback address the agent listens on. The agent checks the tenant's
`workload-network` documents for the calling unit, carries the connection over
the mutually authenticated link between nodes, and the far agent hands it to a
ready instance. `loadBalancer` ports and HTTP routes are served by the host's
listener, and outbound connections leave through the host's egress path. The
unit still has no interface but loopback. An attacher replaces this path whole:
a node has one or the other, never both.

**Privileges.** A unit container runs with no-new-privileges and never as host
uid 0 outside a privilege class.

**Staged pull.** The pull runs four stages in order:

1. verify: the manifest's signature, provenance and cluster-manifest listing,
   through `orchestration.ImageVerifier` and `ProvenanceVerifier`, before any
   layer is fetched or unpacked;
2. decrypt: until `image-encryption`, an encrypted layer is refused with a
   typed error;
3. check: each plaintext layer against the signed configuration;
4. unpack.

### Co-location

Container jobs on a host that also runs quicbaasd go to a fleet node agent
that runs there as a separate process. This includes a single-node deployment.

- **Enrollment.** The agent enrolls against the local server like any other
  node: `server_addr` is `https://localhost:<rest-port>`, `server_ca_file` is
  the local CA, and the node certificate comes from that CA. The server
  certificate carries the loopback names. A loopback `bind_addr` is registered
  as dialable.
- **No in-process runtime in quicbaasd.** The embedded fleet node runs inside
  quicbaasd, which has no cgo, so it cannot link libcontainer.
- **Builds.** `make build-agent` builds the agent with `CGO_ENABLED=1`, and
  `make build-agent-fips` its FIPS twin.
- **Bind address.** `fleet serve` binds `127.0.0.1:9091` unless `--bind` names
  another address. `fleet deploy` binds the advertised host by default; it binds
  a wildcard only when `--bind` names one.
- **Work-dir lock.** The owner label on containers is the work dir, and each
  startup sweep (`SweepOwned`) removes every container that carries its label.
  Each runtime therefore takes an exclusive lock on its work dir at startup. A
  process that cannot take the lock refuses to start.
- **Clusters.** Only that node's own server can dial a loopback registration.
  A co-located agent in a cluster therefore sets a routable `advertise_addr`,
  and enrollment checks it with the reachability probe.

## Services and lifecycle verbs

A `Service` is a signed manifest, stored in go-qrdb, scoped to a tenant, with
compare-and-swap writes. The fields, defaults and validation are in the
[unit and native descriptor schema](../native-descriptor/engineering.md), which
also says which of them main has.

**The verbs** are `deploy`, `undeploy`, `redeploy`, `start`, `stop`, `resume`
and `restart`. They are served on REST, gRPC, QUIC, MCP, Unix and embedded, and
in the SDK as `SDK().Compute().Services()`.

| Verb | Legal from |
|---|---|
| `start` | stopped |
| `stop` | running |
| `resume` | halted |
| `restart` | running or halted |
| `undeploy`, `redeploy` | any settled state |

**Composition.** A node serves the verbs only when the program that builds it
passes `server.WithServicePlane` a `ServicePlaneRuntime`; there is no
configuration key for it. Its `Verifier` is the only trust in manifests.
Without a `Launcher` the node runs each instance through the host's Docker or
Podman, with the `init`, `main` and `sidecar` containers of its unit. That
launcher refuses more than one container when the engine has no sandbox. It
refuses a `secret` volume and an environment variable that references a secret.
It refuses a reference to a parameter (as a variable or a volume) when the node
does not measure its launches, and in a unit of more than one container. It
runs the readiness and startup probes of each instance, and refuses an
`httpGet` or `tcpSocket` probe that does not name the service's first port or
whose network policy is `egress-none`. It refuses a liveness probe and a restart
policy. It attaches a service's volumes through the provider in
`ServicePlaneRuntime.Volumes`: see
[Service volumes](../orchestration/volumes.md#service-volumes).

**The core** is `pkg/serviceplane`: the `Manifest` and its validation, `Sign`
and the `Keyring` verifier (Ed25519, ECDSA P-256 and P-384, over a
domain-separated payload kept as signed), the tenant-scoped `Store` whose
writes go through a `Guard` (go-qrdb's `cas.Writer`), and the `Plane`.

- Each verb first claims a deployed service by a guarded swap to
  `transitioning`, so of two racing nodes one acts.
- While a verb's launcher or grant call runs, the plane renews the claim. Only
  a claim whose holder stopped is recovered as stale. A verb that finds its
  claim taken over cancels that call and writes nothing more.
- A failed launch, halt or revoke leaves the service `halted` with the reason.
- A failed grant on deploy revokes the grants already made and releases the
  name.

**Job verbs.** The same service has `DeployJob`, `UndeployJob`, `GetJob` and
`ListJobs` for a tenant's signed jobs. They are served on REST (under
`/api/v1/services/jobs`), gRPC, MCP and embedded, in the SDK by the same
client, and by the CLI as `quicbaas services job deploy|undeploy|get|list`.
Deploy and undeploy take `services:deploy`; get and list take
`services:control`.

**On deploy, the platform grants the service** five things, in this order.
`pkg/serviceplane/grants` implements them, and `grants.All` builds them.

1. **Secrets.** The secrets under `services/<name>/` are bound to the identity.
   This grant comes first, so the namespace is reserved before a credential is
   written into it.
2. **Identity.** An x509-svid (`ProfileNameX509SVID`) for
   `spiffe://<trust domain>/tenant/<tenant>/svc/<name>.<namespace>`, issued by
   go-xkms from a fresh P-256 key. The trust domain is the deployment's
   `iam.spiffe_trust_domain`. The namespace is `default` when the manifest
   names none; a tenant's own manifest may not use one that begins `sys-` or
   `ext-`.
3. **Certificate.** An ACME leaf for `<name>.<tenant>.<domain>`. The domain is
   `ServicePlaneRuntime.Domain`, by default the trust domain.
4. **Name.** A lease in `pkg/registry`.
5. **RBAC.** `iam.WorkloadRoleBinder` makes the SPIFFE ID a machine principal
   that logs in by mTLS only, holding the tenant's stored role the manifest's
   `role` names. A role the tenant has not stored refuses the deploy, and so
   does the Security Officer role. It never widens an account that is not
   mTLS-only.

Certificate and key are kept as one PEM bundle under `services/<name>/svid` and
`services/<name>/tls`, in the tenant's scope, so two tenants' services of one
name never share credentials. A tenant secret that already exists under
`services/<name>/` refuses the deploy with `grants.ReservedSecretError`, which
names the path; the plane never overwrites it. Unless it belongs to a running
service, delete that secret through the secrets API and deploy again, or deploy
under another name.

A redeploy keeps every grant that still fits the manifest. An SVID under
another ID is reissued and the old one revoked. Undeploy revokes the
certificates, removes the role and destroys what was stored. A certificate whose
issuer the node cannot reach is left to expire.

*Planned:* secrets released only against the instance's launch measurement
(`unit-identity`), the rest of unit composition (`unit-composition`: the node's
own launcher already runs a unit of several containers on an engine with a
sandbox), and more than one replica (`service-scale`).

**Placement** reuses `pkg/scheduler/placement`, with the service as the
placement group. It does not use the fleet `PlacementSpec` of row
`declarative-placement`, which places workload classes on hosts.

- **Who asks.** A plane with a service placer (`ServicePlaneRuntime.Placer`)
  asks the engine for the node of the service's instance,
  `<name>-0.<namespace>`, under the service's tenant. It asks on deploy, before
  the first grant and the first launch. Job runs have a placer of their own.
- **No node.** A placement that no node satisfies refuses the deploy with
  `ErrPlacement`. The placement is released and the record removed. If the
  release fails, the record stays, halted, for an undeploy.
- **The record** keeps the node and the name of the placed workload.
- **A failed launch** leaves the service halted and still placed, for a resume
  or an undeploy.
- **Rollout slots** run on the node of the record. They are not placed apart.
- **Another node.** The node's own launcher runs only an instance placed on its
  node. It answers any other with `ServiceNodeUnreachableError`.
- **Undeploy** deletes the records the service owns, then releases the
  placement, then removes the service's record.
- **No placer.** A plane without a service placer leaves the node to its
  launcher. The node's own launcher then takes the node that serves the deploy.

`FleetDeployService`, the SSH install of the node agent, is node bootstrap; its
verbs are not service verbs.

### A sandbox provider that is gone

A unit of the `confidential-vm` class runs on the sandbox provider of its node.
The aliases `kata-qemu-snp` and `kata-qemu-tdx` are not a platform requirement: such a unit runs on the provider of whatever platform its node has.
If the node starts without that provider while such units still run, the server
cannot reach them: `Halt` and `Remove` refuse with `no sandbox provider`, and so
does an undeploy, because it cannot tell that the unit has stopped. The refusal
keeps the record of the unit, so nothing that still runs is forgotten.

To recover:

1. Register the provider for the same platform class on that node again, and
   start the server with it.
2. Repeat the halt or the undeploy. It now reaches the unit.

Do not delete the record by another way before the unit has stopped: the
confidential VM would keep running with nothing that names it.

### Releases, generations and rollout

A `serviceplane.Release` carries the unit template with every container image,
the manifest, policy, reference values and provenance, all signed together. It
is signed by `SignRelease` and checked by `Keyring.VerifyRelease`, under a
domain that differs from the manifest's, so neither signature verifies as the
other.

`pkg/serviceplane/rollout` holds the one rollout controller. It drives one
interface:

```go
type Strategy interface {
    Name() string
    Plan(slots *Slots, target *serviceplane.Release) (*Rollout, error)
    Step(ctx context.Context, r *Rollout) (Phase, error)
    Rollback(ctx context.Context, r *Rollout) error
}
```

`ABSwitch` is the only strategy: it starts the new release in the idle slot,
appraises it, then switches the registry name. The previous release is kept for
an immediate rollback. `BlueGreen` and `Canary` are *planned* on the same
interface; there is never a second controller.

- The controller acts only while its `scheduler.LeaderChecker` says it leads.
  It refuses a release that is forged, for another tenant, or of kind `node`.
- It claims the service by writing the rollout into the slot record through the
  `Guard`. A controller that finds a rollout in flight refuses, and one whose
  write loses stops.
- `ResumeAll` takes over the rollouts a former leader left in flight. The
  node's recovery tick calls it.
- Each claim takes the service's next `Epoch`, and every fill, drain and switch
  carries it as a `Fence`. The runtime and the registry refuse an older epoch
  (`ErrFenced`), so a superseded leader's delayed side effect never lands.
- A filled slot whose release sets a readiness or a startup probe is not ready
  until its node reports it ready (`Service.SlotUnready`). That report only
  records; it calls no grant. `SwitchSlot` waits up to five minutes for the
  slot to be ready, and holds no claim while it waits. If the slot is still not
  ready, the switch is refused (`ErrTransition`), and the active instance and
  its name stay as they were.
- A failed step rolls back (`rolled_back`); a failed rollback is recorded as
  `failed`. A rollback whose switch back fails leaves the target slot running,
  since the name may still route to it.

The node builds the controller only when its `ServicePlaneRuntime` supplies an
`Appraiser` and a `Keyring` verifier that holds a key; otherwise a release
redeploy is refused. Without a `TransparencyLog` the switch is refused
(`ErrNoReceipt`).

`redeploy` takes a signed release on every transport that serves the verbs.

*Planned:* staged node upgrades by releases of kind `node`.

### Boot node, NBD and the deployer

go-trusted-platform owns provisioning and netboot. A boot node can run here as
a service in the **broker** privilege class, which grants the host network, the
raw DHCP and TFTP sockets (`NET_BIND_SERVICE` and `NET_RAW`) and block-device
access to the attached go-blockstore volumes. Only a tenant the launcher names
as a broker tenant may use the class; any other is refused with
`ErrBrokerClass`.

`pkg/fleet/deploy` installs a node agent on this host or over SSH.

*Planned:* the boot node delivered as a signed `Release`, and netboot-media
streaming and go-trusted-platform's deployer in `pkg/fleet/deploy`.

## OCI registry

`pkg/ociregistry` is the one image registry of the stack. quicbaasd serves it
at `/v2/`, and the SDK reaches it as `Compute().Images()` on every transport
but embedded and MCP.

- **Storage.** Blobs and metadata go through the go-quicbaas object-storage
  service, which re-exports go-objstore. go-objstore owns all object storage;
  go-qrdb owns nothing there. The registry is served when that service
  runs and `iam.spiffe_trust_domain` is set.
- **At rest.** A repository rests in the object storage of the tenant that
  owns it, the first component of its name: blobs, manifests, tags and
  referrers, under that tenant's data keys. No blob is shared between tenants,
  and while a tenant is sealed its repositories answer a typed error.
  The registry encrypts no layer itself: the registry-side layer encryptor and
  the file-backed `LocalKMSClient` are not moved.
- **Manifests.** A manifest is stored and served as the exact bytes pushed,
  under the digest of those bytes; tags map to digests. Index manifests,
  `subject` and `artifactType` are kept.
- **Encrypted layers.** Layer media types and annotations are never rewritten,
  so layers in the ocicrypt encrypted-layer format and their key annotations
  pass through as opaque blobs. The registry never holds a layer key. The
  setting `oci_registry.require_encrypted_layers` refuses a manifest that lists an
  unencrypted layer; it reads only the layer media types.
- **Referrers API.** The registry serves the referrers API, indexed on
  `subject`. Provenance depends on it.
- **Uploads.** Blob uploads stream to the object store.
- **Authentication.** A client authenticates by its mTLS workload identity.
  TPM attestation is required as well unless
  `oci_registry.allow_unattested` is set.

## Measured launch

`pkg/orchestration` measures a container before it starts and refuses one it
cannot admit. The program that builds the node turns it on with
`server.WithMeasuredLaunch`, which needs a `HostTPM`.

**Measurement.** `LaunchMeasurement` is built from the image digest, config
hash and policy hash. The runtime appends it to the node's hash-chained
measurement log and calls `HostTPM.ExtendPCR` on the launch register: PCR 23
(`MeasurementPCRDefault`) unless the spec names another. No launch extends two
registers. If the extend fails, the container does not start. The Verifier
(`AppraiseQuote`, `pkg/service/attestation_verifier.go`) replays the log
against the quoted PCR and checks the reference-values store.

One check of an entry (`checkLaunchEntry`) runs before the extend and again in
every replay. An image digest and a configuration digest have one spelling,
`<algorithm>:<lowercase hex>` with `sha256`, `sha384` or `sha512` and exactly its
length, and a trust label has no control character. The measurement joins its
fields with zero bytes, so without this rule two different launches could have
the same measurement. A refused entry extends nothing, logs nothing and starts
nothing.

**Launch store.** The record of launches is go-quicbaas's own data and has its
own store, `service.LaunchStore`: the measurement log and the launch bindings of
each node, and the signed cluster manifests. It is on the platform shard, and a
manifest is replaced only by a conditional write. It holds no endorsement,
reference value or attestation result; those are the Verifier's. Its records keep
the keys they had before the store was separate, so a node keeps its log and its
bindings over an upgrade:

| Record | Key |
| --- | --- |
| Measurement log | `__sys:attest/measurement-log/{node}` |
| Launch bindings | `__sys:attest/measurement-log/{node}/launch-bindings` |
| Cluster manifest | `__sys:attest-t/{tenant}/manifest/current` (`__sys:attest/manifest/current` for the system tenant) |

`HostTPM` (`Quote`, `ReadPCRs`, `ExtendPCR`) is the contract with
go-trusted-platform, which implements it on its nodes.

**Reference values.** `service.ImportGoldenValues` imports golden PCR values as
signed CoRIM reference values. Attestation results are kept in go-qrdb
(`NewQRDBAttestationStore`).

**Cluster manifest.** A signed list of the releases a tenant may run, one current
list per tenant, held in the launch store (`service.ClusterManifests`). Its
signer is checked against the `manifest-signer` endorsements of the Verifier's
store.

**Provenance.** The software factory signs SLSA provenance and stores it as a
DSSE referrer of the image (`pkg/provenance`, `sdlc.PublishImageProvenance`). A
measured launch admits a signed image only when that referrer verifies against
the `image-signer` endorsements (`service.NewProvenanceVerifier`). The
worker-image refresher (`pkg/sdlc/workerimage`) publishes it for every image it
pushes when the server is built with `server.WithFactoryProvenance`; a failed
publish fails the push.

**Default deny.** A digest runs only if it is signed, carries provenance and is
listed in the cluster manifest. An operator can allow unsigned images for a
named scope (`UnsignedImageGrants`). The grant is recorded in the measurement
log, so it appears in the node's evidence.

## Service policy

`pkg/policy` is the one engine. It dispatches on the policy kind through a map,
one evaluator per kind. `Engine.Load` verifies a document's signature and
validates its spec before anything in it is used.

- **Policy documents** are data. They are signed with the tenant key through
  go-xkms, stored in go-qrdb, and verified on every read.
- **Enforced today.** The orchestrator reads the tenant's documents named
  `default` (`pkg/policy/tenantpolicy`): `sandbox`, `trust`, `mount` and
  `sandbox-network` on a spawn, `communication` on a worker assignment or a peer
  message, `lifecycle` before a review criterion's command, and `spend` when a
  project is admitted, beside the tenant's own spend limits. They tighten the
  operator's policy and never loosen it; a document that cannot be read or
  verified refuses the action. An `intake` document decides whether a project
  admits new work.
- **Planned.** `role` and `workload-network` documents can be stored and are
  not enforced yet. Image admission is configured in code ([Measured launch](#measured-launch)).
- **New kinds** add an evaluator, never an engine. The kinds and the model they
  share are in the [policy model](../service-policy/engineering.md).
- **IAM authorization** stays with go-qrdb's policy decision point. The policy
  engine is never a second engine for the same decision.

## Transparency-log records

The rollout controller appends a record to its `TransparencyLog` for each
release deployment and slot switch, and fails closed: with no receipt the slot
does not switch. `pkg/security` `AuditLogger` remains the operational audit.

The log is an interface the composing program supplies; no node wires one by
default. *Planned* (row `transparency-log`): the go-xkms log behind it, and
records of admission decisions, policy changes and cluster-manifest versions.

## Rejected alternatives

| Alternative | Why rejected |
|---|---|
| Keep calling `crun`, `podman` and `skopeo` | The runtime would depend on host binaries |
| libpod in-process | libpod still launches `conmon` and an OCI runtime binary |
| The runtime inside quicbaasd | quicbaasd would need cgo; the agent carries the cgo build instead |
| A second rollout controller per strategy | Strategies share one controller through `Strategy` |
| Rewriting the policy engine in rego | The Go evaluators keep their tests; rego rules map onto the kinds |
| File-backed registry storage and keys | They form a second datastore beside go-qrdb |

## What the plane does not do

- It implements no log, Merkle tree or proof code; that comes from go-qrdb and
  go-xkms.
- It does no image signing or evidence checking of its own; go-xkms provides
  both.
- It does not make authorization decisions; go-qrdb does.
