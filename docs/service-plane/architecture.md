# Trusted service plane: architecture

> **Status: NORMATIVE** · Last verified: 2026-11-14
> The design for the SPEC rows `container-runtime`, `services`, `oci-registry`,
> `measured-launch` and `service-policy`. Each row's status is in
> [SPEC.md](../SPEC.md); the parts already built are noted where they appear.

The trusted service plane runs signed, measured services on fleet nodes. It
has one container runtime, one service manifest with lifecycle verbs, one
rollout controller, one OCI registry, measured launch with default deny, and
one policy engine.

Code that another layer owns today moves here with its history and tests,
through a path-filtered history merge, and is wired here before the copy it
replaces is removed. Code that belongs to a lower layer moves there and is
consumed through `sdk/go`. Package names are this repo's:
`internal/containerruntime`, `pkg/ociregistry`, and the Verifier in `pkg/service`.

## Container runtime

The row `container-runtime` provides one container runtime,
`internal/containerruntime`, internal to this module and not a public API. It is moved in from go-trusted-platform
`pkg/compute/podman`. The parts already built are described in
[agent-fleet: Container runtime](../agent-fleet/architecture.md#container-runtime).

**The exec core is the one rewrite.** The `crun`, `podman` and `skopeo` calls
are replaced by three in-process libraries:

- `go.podman.io/image/v5` for pull, copy and the signature hooks;
- `go.podman.io/storage` for layer unpack;
- runc `libcontainer` for create, start, kill and delete.

**Sandbox first.** The runtime creates a sandbox, then containers that join
it. A sandbox holds:

- its network, IPC and UTS namespaces, kept open by the agent as pinned
  namespace files, with no holder process;
- its cgroup parent: each container's cgroup is a child of it, so limits and
  kill apply to the unit as well as to the container;
- one `/dev/shm`, bound into every container of the sandbox;
- its hostname, DNS settings, ports and network mode.

The pid and mount namespaces stay per container. A sandbox holds every
container of its unit (`unit-composition`). A measured launch
stays per container and its record names the sandbox.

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
runtime still contains no network code and the unit still has no interface but
loopback. An attacher replaces this path whole: a node has one or the other,
never both.

**Privileges.** A unit container runs with no-new-privileges and never as host
uid 0 outside a privilege class.

**Staged pull.** The in-process pull runs four stages in order:

1. verify: the manifest's signature, provenance and cluster-manifest listing,
   through the go-xkms verifiers passed in as `orchestration.ImageVerifier`
   and `ProvenanceVerifier`, before any layer is fetched or unpacked;
2. decrypt: until `image-encryption`, an encrypted layer is refused with a
   typed error;
3. check: each plaintext layer against the signed configuration;
4. unpack.

The rest of the package moves unchanged. It implements
`orchestration.ContainerRuntime` and that interface's optional interfaces.

**Contract tests.** The rewritten core must pass the following tests. Only the
argv-building tests leave with the old exec core: `TestExecContainerRuntime_BuildRunArgs*`,
`TestBuildExecArgs`, `TestGPUFlag` and `TestExecContainerRuntime_AutoDetect`.

- From go-trusted-platform:
  - `manager_test.go`;
  - `attach_test.go`, `exec_test.go`, `attestation_test.go`, `metrics_test.go`,
    `types_test.go`, `config_test.go` and `errors_test.go`;
  - from `runtime_test.go`: `TestRuntimeConfig_Validate`, `TestParseUserSpec`,
    `TestOCIConfigStructs`, `TestOCIResources`, `TestOCICapabilities` and
    `TestOCINamespace`;
  - `TestRuntime_TPMDeviceComesOnlyFromTheContainerConfiguration` and
    `TestRuntime_ResourceLimitsReachTheContainer`.
- From this repo:
  - `TestExecContainerRuntime_{Run,Stop,Remove,Logs,IsRunning}Validation`;
  - `TestContainerSpec_Validation` and `TestContainerMount_Validate`;
  - `TestExecContainerRuntime_VerifyPinnedImage` and
    `TestExecContainerRuntime_RunRejectsUnpinnedAtPinnedLevel`;
  - `TestExecContainerRuntime_Exec_*` and `TestExecContainerRuntime_RunInteractive_*`;
  - `TestSweepOwned_*`, `TestInspectImage_*` and `TestRunImage_*`.

Whether two pieces end, once the agent runs units and sessions on this runtime
and carries their connections (`unit-network`), is the project owner's decision
(row `exec-runtime-removal`):

- `ExecContainerRuntime`: `pkg/orchestration/container_runtime*.go`,
  `container_exec.go`, `container_sweep.go`, `container_reaper.go`, and the
  shell-outs in `container_image.go`;
- the docker/podman selector in `pkg/fleet/container_runtime.go`.

**Where it runs.** The runtime lives in the fleet node agent. The agent is
built with cgo for libcontainer's `nsenter` init step. quicbaasd stays
`CGO_ENABLED=0` and drives the agent over the platform transports with mTLS.
The Go-native FIPS 140-3 module is pure Go, so the agent's cgo build does not
affect it: a `CGO_ENABLED=1 GOFIPS140=latest` binary still reports
`fips140.Enabled()`. `nsenter` links no crypto.

### Co-location

If jobs run on a host that also runs quicbaasd, a fleet node agent runs on
that host as a separate process. This includes a single-node deployment.

- **Enrollment.** The agent enrolls against the local server like any other
  node:
  - `server_addr` is `https://localhost:<rest-port>`;
  - `server_ca_file` is the local CA;
  - the node certificate comes from that CA.

  The server certificate already carries the loopback names
  (`pkg/server/server_cert_sans.go`). A loopback `bind_addr` is registered as
  dialable.
- **No shared container runtime in quicbaasd.** The embedded fleet node runs
  inside quicbaasd, so it cannot link libcontainer. On the server's host,
  container jobs go to the co-located agent. The embedded node keeps only
  backends that launch no container.
- **Builds.** The agent needs a linux build target with `CGO_ENABLED=1`, plus a
  twin with `GOFIPS140=latest`. That build is the `fleet deploy` default.
- **Local install and bind address.**
  - A co-located agent installs locally with the same unit and start script,
    and needs no sshd.
  - Its default bind address is the advertised host, never the wildcard.
- **Work-dir lock.** The owner label on containers is the work dir, and each
  startup sweep (`SweepOwned`) removes every container that carries its label.
  Each runtime therefore takes an exclusive lock on its work dir at startup. A
  process that cannot take the lock refuses to start.
- **Clusters.** In a cluster, only that node's own server can dial a loopback
  registration. A co-located agent in a cluster therefore sets a routable
  `advertise_addr`, and enrollment checks it with the reachability probe.
- **Ports.**
  - The agent's default port, 9091, does not collide with the server's REST,
    QUIC, gRPC or raft ports.
  - It does collide with the dev cluster's second node gRPC port
    (`pkg/config/devcluster.go`). One of those two defaults moves.

## Services and lifecycle verbs

The row `services` makes a `Service` a signed manifest, stored in go-qrdb,
scoped to a tenant, with CAS-arbitrated writes. The manifest holds:

- the unit template: a list of containers, each with a role (`main`, `init`
  or `sidecar`), its image digest and provenance reference;
- the scale;
- the sandbox, mount and network policy references;
- resources, volumes and ports;
- the built-in role the service runs under;
- the name, `<name>.<namespace>`, in the namespace `default` when none is
  given;
- placement, declared in the placement engine's own terms (constraints,
  affinity, anti-affinity, spread and strategy) and applied per instance with
  the service as the placement group. It does not use the fleet
  `PlacementSpec` of row `declarative-placement`, which places workload
  classes on hosts.

Every field, its default and its validation are in the [unit and native descriptor schema](../native-descriptor/engineering.md).

Each running instance is a record of its own: its ordinal, node and release
generation. More than one container in a unit is `unit-composition`; more
than one replica is `service-scale`.

**Verbs.** `deploy`, `undeploy`, `redeploy`, `start`, `stop`, `resume` and
`restart` live in one `ServicePlane` service in `pkg/service`. They are served
on REST, gRPC, QUIC, MCP, Unix and embedded, and in the SDK as
`SDK().Compute().Services()`.

**Job verbs.** The same service has `DeployJob`, `UndeployJob`, `GetJob` and
`ListJobs` for a tenant's signed jobs. They are served on REST (under
`/api/v1/services/jobs`), gRPC, MCP and embedded, in the SDK by the same
client, and by the CLI as `quicbaas services job deploy|undeploy|get|list`.
Deploy and undeploy take `services:deploy`; get and list take
`services:control`.

**Built: the core.** `pkg/serviceplane` holds the model and the rules the
service serves: the `Manifest` and its validation (the role is a go-qrdb
built-in role other than `so`), `Sign` and the `Keyring` verifier (Ed25519,
ECDSA P-256 and P-384, over a domain-separated payload kept as signed), the
tenant-scoped `Store` whose writes go through a `Guard` (go-qrdb's
`cas.Writer`), and the `Plane`. Each verb on a deployed service first claims
it by a guarded swap to `transitioning`, so of two racing nodes one acts.
While a verb's launcher or grant call runs, the plane renews the claim, so
only a claim whose holder stopped is recovered as stale; a verb that finds
its claim taken over cancels that call and writes nothing more. Legal
transitions: `start` from stopped, `stop` from running, `resume` from
halted, `restart` from running or halted, and `undeploy` and `redeploy` from
any settled state. A failed launch, halt or revoke leaves the service
`halted` with the reason. The five grants come in through one `Grant` per
kind, in the order identity, certificate, name, RBAC, secrets; a failed grant
on deploy revokes the grants already made and releases the name. Plan:
[docs/plans/1687.md](../plans/1687.md).

**On deploy, the platform grants the service:**

- a workload identity: an x509-svid from go-xkms,
  `spiffe://<tenant>/svc/<name>.<namespace>`, where the tenant is the SPIFFE
  trust domain and `<name>.<namespace>` is one path segment;
- a certificate through the re-exported go-xkms ACME;
- a name in `pkg/registry`;
- RBAC grants from the stored role of the tenant its `role` names;
- the secrets it references, released to its instances only: against the
  instance's launch measurement through go-xkms `attested-key-release`
  (`unit-identity`), and only when the service's role holds the grant on the
  secret's path.

**Built: the grants.** `pkg/serviceplane/grants` implements the five over
go-xkms, the registry, IAM and secrets; `grants.All` builds them in plane
order. The identity is
`spiffe://<trust domain>/tenant/<tenant>/svc/<name>.<namespace>`: its
workload path is `svc/<name>.<namespace>`, one segment, the manifest's
`namespace` (`default` when it names none; a tenant's own manifest may not
use one beginning `sys-` or `ext-`). It is under the operator trust domain
`grants.Config.TrustDomain` (`iam.spiffe_trust_domain`) with the tenant in
the path, the form the go-xkms CA stamps and go-qrdb's mTLS login derives
the tenant from, so the SVID passes `TenantFromCert` like any workload's;
the tenant as the trust domain awaits a maintainer decision. A redeploy into
another namespace reissues the SVID and rebinds the secret namespace the
service held. Its x509-svid
(`ProfileNameX509SVID`) and the ACME leaf for `<name>.<tenant>.<domain>`
are issued as the tenant's from a fresh P-256 key, and certificate and key are stored under
`services/<name>/svid` and `services/<name>/tls`. The name is a registry
lease, RBAC binds the manifest's role to the identity, and the secrets grant
binds `services/<name>/` to it. The plane stores these under the tenant's
scope (`tenant/<tenant>/services/<name>/...`), the same place the secrets
service maps the tenant's `services/<name>/` to, so two tenants' services of
one name never share credentials. A tenant secret already under
`services/<name>/` (at a reserved `svid`, `tls` or `binding` name, or any
other) refuses the deploy with `grants.ReservedSecretError`, which names the
path; the plane never overwrites it. Cleanup: unless it belongs to a running
service, the tenant deletes that secret through the secrets API and deploys
again, or deploys under another name. The identity and certificate grants keep
their credential as one `data` PEM bundle (certificate, then key), which the
secrets API serves to the bound workload. A redeploy keeps every grant whose
ref still fits the manifest; an SVID under another ID is reissued and the old one
revoked; undeploy revokes the certificates and destroys what was
stored. The `RoleBinder` over go-qrdb IAM is `iam.WorkloadRoleBinder`: the
SPIFFE ID is a machine principal (username the SVID's CommonName, active,
mTLS-only, no email login key) holding the stored role of the tenant the
manifest's `role` names, built-in or the tenant's own (a role the tenant has
not stored refuses the deploy; the Security Officer role is refused); it never widens an
account that is not mTLS-only, and a revoke removes the role. The node builds
them: a `ServicePlaneRuntime` with no grants gets `grants.All` over the node's
go-xkms CA, secrets manager, platform registry and `iam.WorkloadRoleBinder`,
its names under `ServicePlaneRuntime.Domain` (default: the trust domain).

**Placement** reuses `pkg/scheduler/placement`. `FleetDeployService`, the SSH
install of the daemon itself, stays as node bootstrap. Its verbs are not
service verbs.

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

One `Release` object carries the unit template with every container image,
the manifest, policy, reference values and provenance, all signed together. It serves both service redeploys and
go-trusted-platform's staged node upgrades.

The rollout acts on sets of instances by release generation. The A/B switch is
the case of two generations: a redeploy starts the new generation, appraises
it, then switches the registry name. The previous generation is kept for an
immediate rollback.

Exactly one rollout controller exists. It is leader-elected through the
scheduler's leader election and drives one interface:

```go
type Strategy interface {
    Plan(current, target Release) (Rollout, error)
    Step(ctx context.Context, r *Rollout) (Phase, error)
    Rollback(ctx context.Context, r *Rollout) error
}
```

`ABSwitch` is the first strategy. `BlueGreen` and `Canary` are later
strategies on the same interface; there is never a second controller.

**Built: the release and the controller.** `serviceplane.Release` is signed
by `SignRelease` and checked by `Keyring.VerifyRelease`, under a domain that
differs from the manifest's, so neither signature verifies as the other.
`pkg/serviceplane/rollout` holds the A/B `Slots` record per service, the
`Strategy` interface (`Name`, `Plan(slots, target)`, `Step`, `Rollback`),
`ABSwitch` over a `SlotRuntime`, an `Appraiser` and a `NameSwitch`, and the
`Controller`. The controller acts only while its `scheduler.LeaderChecker`
says it leads, and refuses a release that is forged, for another tenant, or
of kind `node`. It claims the service by writing the rollout into the slot
record through the `Guard`, and writes each phase against the record it
read; a controller that finds a rollout in flight refuses, and one whose
write loses stops. `Resume` lets a new leader take over a rollout in flight.
`ResumeAll` resumes every one, and the node's service-plane recovery tick
calls it each minute, so the current leader takes over a rollout its
predecessor left in flight. Each claim takes the service's next `Epoch`,
and every fill, drain and switch carries it as a `Fence`: the runtime and
the registry refuse (`ErrFenced`) an epoch older than the newest they took
for the service (`EpochGate`), so a superseded leader's delayed side effect
never lands. A failed step rolls back (`rolled_back`); a failed rollback is
recorded as `failed`. A rollback whose switch back fails leaves the target
slot running, since the name may still route to it. `rollout.PlaneRoller`
drives the plane's own slot
verbs. `FillSlot` and `DrainSlot` are the slot runtime (over the plane's launcher),
`SwitchSlot` is the name switch (it moves the name grant), and the plane
fences each with the claim's epoch. A filled slot whose release sets a
readiness or a startup probe is not ready until its node reports it ready
(`Service.SlotUnready`); that report only records, and calls no grant.
`SwitchSlot` waits up to five minutes for the slot to be ready, holding no
claim, and otherwise refuses with `ErrTransition`, leaving the active
instance and its name untouched. The node builds the one controller over
the platform shard, gated by the shard's leader, when its
`ServicePlaneRuntime` supplies an `Appraiser` and a `Keyring` verifier;
otherwise a release redeploy is refused. Not built: a node appraiser over
measured-launch evidence, and a release redeploy on the transports.

### Boot node, NBD and the deployer

go-trusted-platform owns provisioning and netboot. It delivers its boot node,
including the NBD server, as a signed `Release`.

This repo hosts that release as a service in the **broker** privilege class.
The broker class grants:

- host network;
- the raw DHCP and TFTP sockets;
- the NBD port;
- block-device access to the attached go-blockstore volumes.

The boot node also gets what every service gets: the lifecycle verbs, rollout
by release generation, measurement and transparency-log records.

go-trusted-platform's `pkg/bootstrap/deployer` moves to `pkg/fleet/deploy`,
beside `FleetDeployService`. It keeps:

- the `Deployer` interface;
- SSH install and netboot-media streaming;
- `DeployConfig` and `DeployResult`;
- its tests.

Its local `docker run` and `docker load` calls are repointed to the service
plane's `deploy` verb. The docker default and the docker/podman runtime field
are removed.

## OCI registry

The row `oci-registry` moves go-trusted-platform's `pkg/registry` into
`pkg/ociregistry`, together with its distribution handler, its gRPC adapter
and its tests. The registry is served at `/v2/` and in the SDK as
`Compute().Images()`. It is the one registry of the stack. The move keeps:

- the distribution routes;
- the auth handler.

- **Storage.** Blobs and metadata go through the go-quicbaas object-storage
  service, which re-exports go-objstore. go-objstore owns all object storage;
  go-qrdb owns nothing there.
- **At rest.** A repository rests in the object storage of the tenant that
  owns it, the first component of its name: blobs, manifests, tags and
  referrers, under that tenant's data keys. No blob is shared between tenants,
  and while a tenant is sealed its repositories answer a typed error.
  The registry encrypts no layer itself: the registry-side layer encryptor and
  the file-backed `LocalKMSClient` are not moved.
- **Manifests.** A manifest is stored and served as the exact bytes pushed,
  under the digest of those bytes; tags map to digests. Index manifests,
  `subject` and `artifactType` are kept. The parsed form is an index only.
- **Encrypted layers.** Layer media types and annotations are never inspected
  or rewritten, so layers in the ocicrypt encrypted-layer format and their key
  annotations pass through as opaque blobs. The registry never holds a layer
  key. A tenant setting refuses a manifest that lists an unencrypted layer; it
  reads only the layer media types of the pushed manifest.
- **Referrers API.** The registry serves the referrers API, which provenance
  depends on. It is built here, indexed on `subject`.
- **Uploads.** Blob uploads stream to the object store.
- **Authentication.** Two methods are wired:
  - mTLS workload identity through the go-qrdb auth chain;
  - TPM attestation through go-xkms peergate, re-exported.

  `RequireAttestation` is on by default.

## Measured launch

The row `measured-launch` moves go-trusted-platform's `pkg/compute/container`
into `pkg/orchestration`. The move keeps:

- the measurement log and its hash chain;
- `FleetContainerAttestor`;
- IAK binding.

Its quote checks call the Verifier's `AppraiseQuote`
(`pkg/service/attestation_verifier.go`), which calls go-xkms evidence
primitives. Launch-time PCR checks use `AppraiseQuote` against the
reference-values store. There is no per-spec PCR list.

Two more go-trusted-platform pieces move in:

- **Golden values** (the profile baseline, the TPM golden PCRs, the golden
  values, and the registry's required PCRs) move into the reference-values
  store as signed CoRIM reference values, with a one-time import.
  go-trusted-platform reads them back through `SDK().Security()`.
- **The attestation store and reporting cache** move into the attestation
  results in go-qrdb (`NewQRDBAttestationStore`).

The raw-TPM evidence checks move to go-xkms, not here.

**Measurement.** Before a container starts, the runtime builds its launch
measurement with `LaunchMeasurement`, from the image digest, config hash and
policy hash. It appends the measurement to the node measurement log and calls
`HostTPM.ExtendPCR` on the launch register, which is the one named by the
constant `MeasurementPCRDefault` unless the spec names another. A node has one
launch register and one implementation of the measurement: no launch extends
two registers. If the extend fails, the container does not start. The Verifier
replays the log against the quoted PCR.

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

`HostTPM` (`Quote`, `ReadPCRs`, `ExtendPCR`) is the contract between the two
repos. It is defined in `pkg/orchestration` and re-exported through `sdk/go`.
go-trusted-platform implements it on its nodes and supplies it to the fleet
agent at startup.

**Cluster manifest.** A signed list of every service release in the cluster,
held in the launch store. Its signer is checked against the `manifest-signer`
endorsements of the Verifier's store.

**Provenance.** The software factory (`pkg/sdlc`) emits SLSA provenance. It is
signed through go-xkms image signing and stored as a DSSE referrer
(`pkg/provenance`, `sdlc.PublishImageProvenance`). A measured launch admits
a signed image only when that referrer verifies against the `image-signer`
endorsements (`service.NewProvenanceVerifier`). The factory's own image build,
the worker-image refresher (`pkg/sdlc/workerimage`), publishes it for every
image it pushes when the server is built with `server.WithFactoryProvenance`
(the factory's signing key, chain, builder ID and the registry's referrers
client); a failed publish fails the push, so no agent is bound to an image a
measured launch would refuse.

**Default deny.** A digest runs only if it is signed, carries provenance and is
listed in the reference values. Each tenant or service may have an audited
`allow-unsigned` policy. That policy is extended into the measurement log, so
it appears in the node's evidence.

## Service policy

The row `service-policy` moves the Go-coded policies into one engine. The
policies come from `pkg/orchestration` and the fleet's sandbox resolver:
admission, sandbox, sandbox-network, mount, trust tiers, communication, role,
lifecycle and spend.

The engine (`pkg/policy`) dispatches on the policy kind through a map, one
evaluator per kind, each in `pkg/policy/<kind>`. Each kind's evaluator is its
existing Go code and tests, moved rather than rewritten. `Engine.Load` verifies
a document's signature and validates its spec before anything in it is used.
The sandbox kind (`pkg/policy/sandbox`) is the first moved: the daemon's
resolver, and an evaluator whose document is the tenant's sandbox policy,
which can only tighten the daemon's.

The daemon reads each tenant's signed `sandbox` and `trust` documents (named
`default`) from the tenant's go-qrdb store through the engine on every spawn
(`pkg/policy/tenantpolicy`). They tighten the daemon's sandbox and trust
policies and never loosen them; a document that cannot be read or verified
refuses the spawn rather than counting as no override. The same provider reads
the `sandbox-network`, `mount`, `lifecycle` and `communication` documents where
the orchestrator takes those decisions, and the `spend` document when a project
is admitted; each only tightens what the daemon or the tenant already sets.

- **Policy documents** are data. They are signed with the tenant key through
  go-xkms, stored in go-qrdb, and verified on load.
- **go-trusted-platform's rego rules** map onto the existing kinds.
- **Later kinds** add an evaluator, never an engine. The `workload-network`
  kind and the model every kind shares are in the
  [policy model](../service-policy/engineering.md).
- **IAM authorization** stays with go-qrdb's PDP. The policy engine is never a
  second engine for the same decision.

## Transparency-log records

The plane appends these records to go-xkms's transparency log through the
re-exported append API (row `transparency-log`):

- admission decisions;
- deployments and generation switches;
- policy changes;
- cluster-manifest versions.

Appends fail closed: if no append receipt comes back, the generation does
not switch. `pkg/security` `AuditLogger` remains the operational audit.

## Rejected alternatives

| Alternative | Why rejected |
|---|---|
| Keep spawning `crun`, `podman` and `skopeo` | The runtime depends on host binaries, and today's rootfs is a placeholder because the image is never unpacked |
| libpod in-process | libpod still launches `conmon` and an OCI runtime binary |
| The runtime inside quicbaasd | quicbaasd would need cgo; the agent carries the cgo build instead |
| A second rollout controller per strategy | Strategies share one controller through `Strategy` |
| Rewriting the policy engine in rego | Moving the Go evaluators keeps their tests; rego rules map onto the kinds |
| File-backed registry storage and keys | They form a second datastore beside go-qrdb |

## What the plane does not do

- It implements no log, Merkle tree or proof code; that comes from go-qrdb and
  go-xkms.
- It does no image signing or evidence checking of its own; go-xkms provides
  both.
- It does not make authorization decisions; go-qrdb does.
