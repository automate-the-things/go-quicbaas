# Volumes

Persistent block volumes for containers, supplied by
[go-blockstore](https://github.com/jeremyhahn/go-blockstore) over its
`VolumeProvider` surface: create, grow-only resize, attach to a device path,
and promote/demote for replicated volumes. SPEC row `orchestration-volumes`
(#1683). go-blockstore supplies the volumes and adds no NBD code; go-quicbaas
adds no NBD server.

## Declaring volumes

A container declares its volumes in `ContainerSpec.Volumes`, one
`VolumeClaim` each (`pkg/container/volume_claim.go`):

| Field | Meaning |
|-------|---------|
| `name` | The volume's name. A relaunch finds the volume by name and reattaches it. |
| `size_bytes` | Usable capacity. A smaller existing volume is grown; a larger one is left alone (resize never shrinks). |
| `fs_type` | `ext4` or `xfs`: a filesystem volume, bind-mounted at `target`. Empty: a raw block device. |
| `target` | The absolute path in the container: the mount point (required with `fs_type`) or the device node's path (optional for a raw volume; empty keeps the host path). |
| `readonly` | Mount or pass the device read-only. |
| `replicas` | Passed to the provider; zero means its natural count. |
| `labels` | Passed to the provider as the volume's labels. |

```json
{"volumes": [
  {"name": "pgdata", "size_bytes": 10737418240, "fs_type": "ext4", "target": "/var/lib/postgresql/data"}
]}
```

A service declares its volumes in the `volumes` of its `Service` manifest;
the node's service launcher maps them onto these claims (see Service volumes
below).

## Launch

The fleet node agent enables volumes with a `volumes` block in its config
(`pkg/fleet/volumes.go`):

```yaml
volumes:
  provider: local          # or drbd
  settings: {}             # the provider's snake_case settings
  node_id: ""              # default: settings.node_id (drbd: settings.node_name), then the host name; given to the local provider too
  staging_dir: ""          # default: <work_dir>/volumes; the provider name is appended
  lock_dir: ""             # default: /run/lock/quicbaas/volumes; must be the same for every daemon on the host
```

`fleet serve` wraps the node's container runtime in `VolumeRuntime`, the
outermost wrapper. Before a container starts it provisions or grows each
claim, attaches it, mounts filesystem volumes under the staging directory and
rewrites the spec with the resulting bind mounts and devices. The measured
launch digest is taken over that resolved spec. Volumes are released in reverse
order when the container stops, is removed or fails to start, and a failed
attach rolls back the claims already attached. A node without a volume
provider refuses any spec that still carries claims.

The wrapper keeps the wrapped runtime's capabilities (image listing, the
orphan sweep, the reaper, trust tiers): callers find them through
`RuntimeAs`, and the reaper still removes through the wrapper. Its teardown
releases volumes even when the container is already gone (an interactive
container runs with `--rm`) and keeps whatever failed to release for the next
Stop or Remove. A release that fails after the container is gone (removed, by
the agent or by the reaper) moves to the retry list instead, which each reaper
pass and each volume launch retries. A rollback runs on a bounded context of its own, so a
cancelled launch still releases; what it cannot release is retried before the
next launch. After mounting a writable claim on an existing volume, the agent
re-runs Resize at the volume's size, so a filesystem grow left undone while
unmounted (XFS grows only mounted) completes. A volume the provider will not
grow while detached is grown right after Attach, before it is mounted, and a
refused grow rolls the attach back. A `node_id` that differs from
`settings.node_id` is refused at startup.

A volume has one owner on a node. A launch whose claim names a volume another
container holds is refused with `ErrVolumeInUse` before anything is attached.
The owner is recorded under both the container's name and its ID, so the
reaper, which lists full IDs, releases a container launched by name. Ownership
is also written to `.quicbaas-attachments.json` in the staging directory; after
a restart the agent holds those volumes until its startup orphan sweep has
removed the old containers, then releases them. Each attachment is written to
the state file before its Attach and again after it, so a node killed part way
through a launch recovers what it attached; a recovered volume that was never
attached counts as released when Detach reports it not attached. The state file lives in the
staging directory, which is scoped to the daemon's work dir and provider, and
one volume runtime holds it exclusively (a lock on
`.quicbaas-attachments.lock`): a second daemon given the same `staging_dir` is
refused with `ErrVolumeStateLocked` at startup. Each owned volume also holds a
host-wide lock, `<lock_dir>/<provider>-<hash of the provider and the settings
that select its backing storage>/<claim>.lock`, from its reservation until its
release, so two daemons with their own work dirs over the same backing storage
never own one volume at once: a launch whose volume another daemon holds is
refused with `ErrVolumeInUse`, and so is a restart that recovers one. For the
local provider that is the volume group alone, and drbd volumes share one
namespace per host, so daemons whose wipe, preflight, encryption or mount
settings differ still share each volume's lock. Beside each lock, a
`<claim>.owner` marker names the owning daemon's state file until the volume's
release, so ownership outlives the daemon process: when a daemon dies while its
containers keep running, another daemon is still refused the volume with
`ErrVolumeInUse` until the owner restarts and releases its recovered volumes.
An operator clears a marker only after confirming the owner's containers are
gone. The agent refuses a
volume launch whose `quicbaas.owner` label is not its work dir
(`ErrVolumeOwnerLabel`), so every volume container is one the startup sweep
removes before the recovered volumes are released.

### Service volumes

The node's own service launcher attaches the volumes a service manifest
declares when the application that composes the service plane names a
provider in `ServicePlaneRuntime.Volumes` (a `fleet.VolumeConfig`; there is
no server config key for it). Its staging directory defaults to
`<data dir>/services/volumes`, with the provider name appended; a given
`staging_dir` must be absolute. A node without a provider refuses a service
that declares a volume, and a broken volume configuration fails the start.

- Each claim is named by the service's tenant, name and volume (`qbsvc-` and
  a hash), not by its slot, so a relaunch or redeploy finds the same data and
  two services that both declare `data` never share a volume.
- A failed launch and a halt release the volumes; the data is kept, never
  deleted.
- Service containers run detached and outlive the server. The state file
  names the container that holds each volume, and a restarted server takes
  over the volumes of the services that kept running
  (`VolumeRuntime.AdoptRecovered`): a later halt or relaunch releases them.
- A second slot beside a running one is refused with `ErrVolumeInUse`, and
  the running slot keeps its volume, so a rollout that runs two slots side by
  side cannot roll a service that has a volume.

Service containers carry no `quicbaas.owner` label, since a fleet daemon's
sweep removes containers by it.

Spawn requests are not volume launches: a sandboxed spawn whose
`container_config` asks for a privilege class, a device or a volume is refused,
and the sandbox policy clears the class and devices it is given.

## Raw devices and the broker class

A raw claim reaches the container as a device (`--device`), and only a spec in
the broker privilege class (`privilege_class: broker`) may carry devices. Any
other spec's raw claim is refused with `ErrDevicePassthroughDenied` before
anything is provisioned. The class and its devices are part of the measured
digest.

## Replicated volumes

go-blockstore's HA controller (`NewVolumeHAController`) elects each replicated
volume's primary through a `VolumeCoordinator`:

- `QRDBVolumeCoordinator`, over a raft-mode go-qrdb. Its leases are cross-node
  ownership arbitrated by a quorum, which a replicated pair managed from both
  of its nodes needs.
- `LocalVolumeCoordinator`, in-process. Its arbitration stops at the process
  boundary, so it is safe only where one process manages the volume.

A standalone go-qrdb grants leases too, on every backend but file and objstore,
which refuse the grant with `*transport.CapabilityUnsupportedError`. No quorum
stands behind them: they arbitrate among the clients of that one node. Where
go-qrdb keeps no leases, use the local coordinator.

A launch over the `drbd` provider promotes each of its volumes itself. A drbd
volume attaches as a Secondary, whose device cannot be opened, so the order is
attach, promote, grow, mount, for raw and read-only claims too. On release the
order is unmount, demote, detach, because Detach refuses a Primary.

- The promotion is journaled before `Promote` runs, so a node that stops part
  way demotes the volume when it recovers (a demote of a Secondary is
  harmless).
- A failed demote keeps the volume held, unmounted and still promoted, and the
  reaper retries the demote and detach. A demote that fails while the volume
  reports a role other than primary counts as done.
- Cross-node exclusion for a launch is DRBD's single-primary rule: `Promote`
  fails while the peer is Primary, and the launch rolls back.

The drbd provider's node is `settings.node_name` (default: the host name);
its `node_id` is a DRBD integer id and is passed through unchanged. The fleet
node agent runs no HA controller, so failover belongs to the `services`
rollout.

## The NBD volume store and diskless boot

The boot node (go-trusted-platform) runs on go-quicbaas as a broker-class
service. It declares the root and data volumes of the diskless nodes it serves
as raw claims, receives them as devices and exports them over NBD. A diskless
node boots over the network from the boot node and attaches its root and data
volumes from that NBD export.

go-trusted-platform's NBD export consumes these types through `sdk/go`
(`sdk/go/orchestration`): the claim, attacher, provider, device, coordinator
and HA controller types are aliases of the server's, so the two never drift.

## See also

- [Architecture](architecture.md): Container Trust and the measured launch.
- [Service plane](../service-plane/architecture.md): the broker privilege class.
