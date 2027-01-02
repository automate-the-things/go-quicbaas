# Kubernetes Deployment Guide

> **Status: NORMATIVE** · Last verified: 2026-12-29

The manifests are in [`deployments/kubernetes`](../../deployments/kubernetes).

QuicBaaS runs on Kubernetes as a 3-node Raft cluster. All three nodes run one
go-quicbaas release tag. The manifests are plain YAML and kustomize; there is
no Helm chart.

| File | What it holds |
|------|---------------|
| `kustomization.yaml` | Namespace, common labels, and the one image tag |
| `namespace.yaml` | Namespace `quicbaas`, Pod Security `restricted` |
| `configmap.yaml` | `quicbaas.yaml`, the node configuration every replica shares |
| `services.yaml` | Headless `quicbaas-raft` (Raft peers) and `quicbaas` (clients) |
| `statefulset.yaml` | Three `quicbaasd node` replicas with a data volume each |
| `poddisruptionbudget.yaml` | Keeps two of three nodes up during voluntary disruption |
| `networkpolicy.yaml` | Raft from QuicBaaS pods only; REST and gRPC from any pod |
| `renew-raft-cert.sh` | Renews one replica's Raft certificate on its existing key |
| `rolling-upgrade.sh` | Moves the replicas to a new release one at a time through the PDB |

## Prerequisites

- Kubernetes 1.25 or newer, and `kubectl` with built-in kustomize (`kubectl apply -k`).
- At least three schedulable nodes. The pods require anti-affinity on
  `kubernetes.io/hostname`, so two replicas never share a node.
- A default StorageClass that provisions `ReadWriteOnce` volumes. Each replica
  claims 20Gi.
- A CNI that enforces NetworkPolicy, if you rely on `networkpolicy.yaml`.
- Access to the `quicbaasd` image under the name the manifests use,
  `ghcr.io/automate-the-things/go-quicbaas/quicbaasd`: see
  [One release tag](#one-release-tag).
- A container runtime that gives each container an `RLIMIT_MEMLOCK` of at
  least 3 MiB. The daemon locks its secrets in memory and sizes that budget as
  the limit minus 2 MiB of headroom (the full default budget when the limit is
  unlimited), and refuses to start when less than a 1 MiB budget remains:
  2 MiB of headroom plus the 1 MiB minimum is the 3 MiB floor. Many runtimes
  default to 64 KiB, which puts every replica into `CrashLoopBackOff`, so set
  the runtime's default memlock ulimit (for example containerd's or CRI-O's
  default ulimits) on every node. Check it with
  `kubectl -n quicbaas exec quicbaas-0 -- sh -c 'ulimit -l'`: the value is in
  KiB, so it must be at least 3072, or `unlimited`. A pod below the floor
  logs `RLIMIT_MEMLOCK of <n> bytes leaves less than the 1048576-byte minimum
  budget after 2097152 bytes of headroom`.

## Ports

| Port | Protocol | Use |
|------|----------|-----|
| 8080 | TCP | REST API (HTTPS) and health probes |
| 50051 | TCP | gRPC (TLS) |
| 63000 | UDP | Raft over QUIC, mutual TLS between the nodes |

## Secrets and trust domain

Create the namespace, four Secrets and the `quicbaas-identity` ConfigMap
before the first apply:

```bash
kubectl create namespace quicbaas

# Raft member identities: spki: plus the SHA-256 of each replica
# certificate's SubjectPublicKeyInfo, keyed by Raft node ID (ordinal + 1).
spki() { openssl x509 -in "$1" -noout -pubkey |
  openssl pkey -pubin -outform DER | sha256sum | cut -d' ' -f1; }
printf '1=spki:%s,2=spki:%s,3=spki:%s\n' "$(spki quicbaas-0.crt)" \
  "$(spki quicbaas-1.crt)" "$(spki quicbaas-2.crt)" > member-identities

# Raft mTLS, public material: the CA and the member identities. Every
# daemon mounts it.
kubectl -n quicbaas create secret generic quicbaas-raft-tls \
  --from-file=ca.crt --from-file=member-identities

# Raft mTLS, private: one certificate and key per replica, named for its
# ordinal. Only the raft-key init container reads it.
kubectl -n quicbaas create secret generic quicbaas-raft-keys \
  --from-file=quicbaas-0.crt --from-file=quicbaas-0.key \
  --from-file=quicbaas-1.crt --from-file=quicbaas-1.key \
  --from-file=quicbaas-2.crt --from-file=quicbaas-2.key

# The operator's SPIFFE trust domain.
kubectl -n quicbaas create configmap quicbaas-identity \
  --from-literal=spiffe-trust-domain=<your trust domain>

# The certificate REST and gRPC serve.
kubectl -n quicbaas create secret tls quicbaas-server-tls \
  --cert=server.crt --key=server.key
```

Issue each Raft certificate for its replica's stable name,
`quicbaas-<ordinal>.quicbaas-raft.quicbaas.svc.cluster.local`. Issue the server
certificate from the CA in `ca.crt` of `quicbaas-raft-tls`, for the names
clients use, such as `quicbaas.quicbaas.svc`, and for the IP address
`127.0.0.1` (`subjectAltName = DNS:quicbaas.quicbaas.svc, IP:127.0.0.1`). The
[startup and liveness probes](#probes) verify it against that CA and that
address: with any other certificate they fail and the pod is restarted every
5 minutes. On a cluster whose certificate does not fit, replace it in
`quicbaas-server-tls` before you apply these manifests.
The `cluster-domain` key of ConfigMap `quicbaas-identity` sets the cluster DNS
domain (default `cluster.local`): on a cluster with another domain, set it, and
use that domain in place of `cluster.local` in every Raft name and SAN in this
guide.

go-quicraft admits a founding member only by its identity. Without the
`member-identities` key the cluster could not bootstrap, so the start command
refuses to launch `quicbaasd` when the key is missing, malformed or lacks a
peer. See [Renewing a Raft certificate](#renewing-a-raft-certificate). The
format matches `raft.member_identities` in
[cluster architecture](../cluster/architecture.md).
No seal credential is created: a node has no credential file and no
environment variable for the seal. Each node starts under `seal.strategy: auto`.
A node with a TPM that is already provisioned for the seal unseals with no
person; any other node starts sealed and refuses `quicbaas barrier init`.
`quicbaasd init` initialises only a node that is the one member of its cluster:
it runs that member alone, so with three members no Raft leader is elected and it
fails. Run the three replicas of this guide on nodes with a provisioned TPM. A node
that was sealed by hand is unsealed as in [A sealed pod](#a-sealed-pod).

The SPIFFE trust domain is stamped into every certificate the cluster issues,
and login resolves the tenant from it. First boot refuses to start without it,
and so does the start command. Choose it once: changing it later invalidates
every issued certificate.

## Deploy

```bash
kubectl apply -k deployments/kubernetes
kubectl -n quicbaas wait --for=jsonpath='{.status.readyReplicas}'=3 statefulset/quicbaas --timeout=10m
```

`kubectl rollout status` does not support the OnDelete update strategy, so the check waits for three ready replicas, and the revision check lives in the upgrade procedure below.

## One release tag

`kustomization.yaml` sets the image tag once, under `images:`. The containers
in `statefulset.yaml` name the image without a tag, so every replica runs the
same build.

The shipped `newTag` is a placeholder that names no image. Before the first
apply, set it to a release whose image serves REST, because the probes and
clients use it: edit the `newTag` line, or run
`kustomize edit set image ghcr.io/automate-the-things/go-quicbaas/quicbaasd:<release>` in
`deployments/kubernetes`. The images of 0.16.0-alpha and 0.16.1-alpha register
no REST routes and never pass a probe, so the build gate refuses them. An image
built from the default `BUILD_TAGS` of the repository's `Dockerfile` includes `rest`.

`test/buildgates/image_tags_test.go` fails when a published Dockerfile's
default tags exclude the probe routes. `test/buildgates/kubernetes_test.go`
refuses `latest`, the two releases above, a second pin, and a container that
carries a tag of its own.

## How the cluster forms

Membership is static, the same shape as
`test/integration/docker-compose.cluster.yml`:

- The StatefulSet gives replica *n* the stable DNS name
  `quicbaas-n.quicbaas-raft.<namespace>.svc.cluster.local`.
- Each container's start command derives the node's settings from its
  ordinal and exports them before `exec quicbaasd node`:
  - `QUICBAAS_RAFT_NODE_ID` is the ordinal plus 1.
  - `QUICBAAS_RAFT_RAFT_ADDRESS` is the node's own DNS name on port 63000.
  - `QUICBAAS_RAFT_LISTEN_HOST` is the pod IP.
  - `QUICBAAS_RAFT_JOIN_ADDRESSES` lists all three members as `id=host:63000`.
  - `QUICBAAS_RAFT_MEMBER_IDENTITIES` holds the other two replicas' entries
    from the `member-identities` Secret key. The node derives its own
    identity from its certificate.
- The `raft-key` init container copies the replica's own certificate and key
  from `quicbaas-raft-keys` to `/etc/quicbaas/raft-node`, the paths the
  ConfigMap names.
- `QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN` comes from ConfigMap `quicbaas-identity`.
- `podManagementPolicy: Parallel` starts all three pods at once. A Raft group
  needs a quorum of members before any of them is ready.
- `quicbaas-raft` sets `publishNotReadyAddresses: true`. The peers can then
  resolve one another before readiness, which waits for the group to form.
- Every node shares `raft.deployment_id: 1` from the ConfigMap.

`cmd/quicbaasd/kubernetes_config_test.go` runs the daemon's configuration path
on the ConfigMap plus replica 1's exports, and checks that it comes up as Raft
node 2 with the three members.

## Probes

All three probes use HTTPS on port 8080. REST always serves TLS.

| Probe | Asked from | Path | What it does | Acts after |
|-------|------------|------|--------------|------------|
| startup | inside the pod | `/api/v1/health/live` | Restarts a container that never answers | 5 minutes: 60 tries, 5 seconds apart |
| liveness | inside the pod | `/api/v1/health/live` | Restarts a wedged process | 5 minutes: 30 tries, 10 seconds apart |
| readiness | the kubelet | `/api/v1/health/ready` | Admits the pod to the `quicbaas` client Service | 15 seconds: 3 tries, 5 seconds apart |

The startup and liveness probes run the image's `wget` against `127.0.0.1`,
where a node listens whether it is sealed or not. The command gives up after
4 seconds without data and the kubelet ends it after 5. It verifies the server
certificate against `/etc/quicbaas/raft-tls/ca.crt`; see
[Secrets and trust domain](#secrets-and-trust-domain) for what that certificate
must name. A container that is restarted gets up to
`terminationGracePeriodSeconds`, 60 seconds, to stop first.

Each `wget` leaves its TLS helper process behind. The pod sets
`shareProcessNamespace: true`, so the pod's own init process reaps it.

`pkg/api/rest/health_paths_test.go` fails if a probe path is not a served route.

### A sealed pod

While a node is sealed it serves REST and gRPC on `server.sealed_bind_host`,
`127.0.0.1` by default, and on its Unix socket. The ConfigMap does not set that
key, so nothing on the pod network can reach the calls that unseal a node, and
the readiness probe keeps client traffic away from the pod.

A sealed node refuses the health routes: `GET /api/v1/health/live` answers 503.
The startup probe runs inside the pod and asks that route, so it restarts a
sealed container after 5 minutes, wherever the sealed listeners bind. Unseal
from inside the pod before that:

```bash
printf '%s' "$PP" | kubectl -n quicbaas exec -i quicbaas-<n> -- \
  quicbaas --address /var/run/quicbaas/quicbaas.sock barrier unseal --passphrase-stdin
```

`$PP` holds the seal passphrase of an initialised barrier. A running node does not
initialise its own barrier; `quicbaasd init` does, before the first start. To
read the state of a sealed node use `/api/v1/barrier/status`, which it does
answer.

After the unseal the node closes the sealed listeners and boots in full, and it
listens again only when that boot is complete. The liveness probe allows
5 minutes for it. The boot needs a Raft leader, so a quorum of unsealed
replicas, and a node that finds no leader within 90 seconds exits; its container
is then restarted and sealed again. When the whole cluster is sealed, unseal a
second replica within 90 seconds of the first.

## Failover

- Losing one node of three keeps the Raft quorum, so the cluster keeps serving.
- Anti-affinity puts the replicas on different nodes, so one Kubernetes node
  failure takes at most one replica.
- The PodDisruptionBudget (`minAvailable: 2`) stops drains and evictions from
  taking a second replica.
- A replaced pod keeps its ordinal, DNS name and PersistentVolumeClaim, so
  it rejoins as the same Raft member with its log.

`make integration-test-cluster` and `make integration-test-cluster-failover`
prove formation, smoke traffic and leader failover on a 3-node cluster of one
build, under Docker. The nightly workflow runs the failover target.

## Upgrades

The StatefulSet uses `updateStrategy: OnDelete`, so applying a new tag
changes no running pod. A StatefulSet `RollingUpdate` would delete the pods
directly, which the PodDisruptionBudget does not gate, and with
`podManagementPolicy: Parallel` it could replace a pod while another replica
is down, leaving one Raft voter.

To upgrade:

1. Change `newTag` in `kustomization.yaml` to the new release and run
   `kubectl apply -k deployments/kubernetes`.
2. Run `sh deployments/kubernetes/rolling-upgrade.sh`.

- It first waits until the StatefulSet controller has observed the applied
  template (`status.observedGeneration` equals `metadata.generation`), so
  the update revision it reads is the new release, not the previous one.
- The script replaces the replicas one at a time, highest ordinal first.
- Before each one it waits until all three replicas are ready, and stops if
  they are not ready within 5 minutes.
- It evicts the pod through the Eviction API, so the PodDisruptionBudget
  (`minAvailable: 2`) is enforced. A refused eviction stops the script.
- It waits for the replacement pod to be Ready and checks that it runs the
  update revision before it moves on; a pod on any other revision stops the
  script.
- It skips a replica already on the new revision. After a stop, wait until
  all three replicas are ready and run it again.

Do not remove pods with `kubectl delete` during an upgrade: a direct
deletion bypasses the PodDisruptionBudget.

## Renewing a Raft certificate

The first formation commits each replica's identity, its `spki:` value, into
the Raft membership. On every restart go-quicraft refuses a replica whose
certificate presents a different key, and refuses a `member-identities` entry
that contradicts a committed one. A replica certificate can therefore be
renewed, for expiry, a SAN change or a reissue from the same CA, but only for
the replica's existing private key. A certificate reissued for the same key
has the same SubjectPublicKeyInfo, so its `spki:` identity does not change.
This section covers a reissue from the same CA.

For replica *n*, keep the current files in `old/` and run:

```bash
# A CSR made with the replica's existing private key.
openssl req -new -key quicbaas-<n>.key \
  -subj "/CN=quicbaas-<n>.quicbaas-raft.quicbaas.svc.cluster.local" \
  -out quicbaas-<n>.csr
# Sign quicbaas-<n>.csr with the cluster CA into quicbaas-<n>.crt, with the
# SAN quicbaas-<n>.quicbaas-raft.quicbaas.svc.cluster.local, as in Secrets.
```

Then run, from the directory that holds the six files and `old/`:

```bash
sh deployments/kubernetes/renew-raft-cert.sh <n>
```

Use the script's path from the repository root, or wherever your checkout is.

- The script exits non-zero before it changes anything when the new
  certificate presents a different key than `old/quicbaas-<n>.crt`, or when the
  certificate deployed in Secret `quicbaas-raft-keys` presents a different key.
- It updates only that replica's certificate in Secret `quicbaas-raft-keys`.
- It evicts the pod through the Eviction API, so the PodDisruptionBudget is
  enforced. A refused eviction stops the script; wait until all three
  replicas are ready and run it again.
- It returns only when the replacement pod is Ready.

Run it for each replica in turn.

A new key is not a renewal. Do not generate a new key for a replica, rebuild
`member-identities` and restart the pods: every restarted replica then
refuses to start, because its key does not match the committed identity. Changing a member's key means removing that member and
adding it back under its new identity while the other two hold the quorum.
These manifests fix each node ID to its ordinal and do not do that. Treat a
compromised replica key as an incident that needs that membership change, and
keep the keys on the replicas they were issued for.

## Security

- The pods run as uid/gid 1000, non-root, with a read-only root filesystem, all
  capabilities dropped, and the `RuntimeDefault` seccomp profile. The node's
  Unix socket is therefore at `/var/run/quicbaas/quicbaas.sock`, on the
  writable `run` emptyDir, the path the image's healthcheck uses.
- Because the pods drop all capabilities and the namespace enforces the
  restricted Pod Security level, `IPC_LOCK` cannot be granted. The memlock
  limit comes from the node's container runtime; see the `RLIMIT_MEMLOCK`
  floor in [Prerequisites](#prerequisites).
- Only the `raft-key` init container mounts `quicbaas-raft-keys`. The daemon
  gets its own key alone, mode `0400` and owned by uid 1000, on a
  memory-backed emptyDir, with no service account token. The kubelet still
  materializes the whole keys Secret for each pod's init container on that
  pod's node, so treat a compromised Kubernetes node as exposing all three
  keys.
- `quicbaas-raft-tls` and `quicbaas-server-tls` mount with mode `0440`,
  readable through `fsGroup: 1000`.
- The data at rest is sealed and auth is on: the ConfigMap sets `seal.enabled: true`
  with `seal.strategy: auto`, and `auth.enabled: true`. No seal credential
  reaches the pods.
- Narrow the client ingress rule in `networkpolicy.yaml` to the namespaces
  that call QuicBaaS.

See the [production checklist](production-checklist.md) before going live.
