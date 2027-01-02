# Upgrading a node and a cluster

> **Status: NORMATIVE** · Last verified: 2026-12-27

How an operator moves a node, and a 3-node Raft cluster, to a newer release. Each step names what supports it. A step nothing supports is marked **Not supported**.

## What a release is

- A release is a git tag `v<major>.<minor>.<patch>-alpha`. Each push to main whose CI run passes gets the next tag, for the root module and for `sdk/go`, and `release.yml` then builds the release. A commit that changes documentation only, one that already carries a `v*` tag, and one the highest tag already contains get no tag. `make release-alpha` does the tagging by hand: it also writes and commits the `VERSION` file, and pushes to the git remote named `dev`. The automatic tag does not change `VERSION`.
- `make release` builds `quicbaasd` and `quicbaas` for linux/amd64, darwin/amd64, darwin/arm64 and windows/amd64, builds the image and scans it. For each platform it packs both programs into one archive in `dist/`: `quicbaas-<version>-<os>-<arch>.tar.gz`, or `.zip` for Windows. The programs in it carry the platform in their names, such as `quicbaasd-linux-amd64`. `dist/checksums.txt` holds the SHA-256 of each of the four archives.
- The release workflow publishes both programs for linux/amd64 and linux/arm64, each also as a `-fips` build, and for macOS. Each program is a file of its own, `quicbaasd-<version>-<os>-<arch>`, not an archive, and the `checksums.txt` of the release covers every program file and the SDK and proto packages.
- The release workflow publishes the image as `ghcr.io/<owner>/<repository>/quicbaasd:<version>`, in lower case, where `<version>` has no `v`; the FIPS image has the suffix `-fips`. The Kubernetes manifests name `ghcr.io/automate-the-things/go-quicbaas/quicbaasd`, the path a release of the repository `automate-the-things/go-quicbaas` publishes to, with a placeholder tag to set before the first apply: see [One release tag](kubernetes.md#one-release-tag).
- `quicbaasd version` prints the version, git commit, build time, Go version and platform of the binary.

## Check a download

Put `checksums.txt` of the same release in the directory of the downloaded files, and run there:

```bash
sha256sum --ignore-missing -c checksums.txt
```

Each file you downloaded must be listed with `OK`. `--ignore-missing` passes over the files of the release you did not download; the command fails when a checksum differs and when it finds no listed file. On macOS, use `shasum -a 256 --ignore-missing -c checksums.txt`. Do not install a file that is not listed with `OK`.

## Before an upgrade

1. Take a backup: `quicbaas backup create <name>`, then `quicbaas backup verify <backup-id>`.
2. Check that every node is healthy: `quicbaas cluster status`, and `/api/v1/health/ready` on each node's REST port.
3. Keep the seal passphrase and the Raft certificates and keys outside the cluster. A node that restarts must unseal, and a Raft member is admitted only with the key it was first admitted with.
4. Read `CHANGELOG.md` of the new release for removed configuration keys. `quicbaasd` refuses to start on a removed key and names it; rename the key before the restart.

**Not supported:** a command that checks a configuration file against a release before the restart. The start is the check.

## One node

1. Stop `quicbaasd`.
2. Replace the binary, or the image tag, with the new release. For a binary, [check the download](#check-a-download) first, unpack it if it is an archive of `make release`, and install the program under the name the node starts, `quicbaasd`.
3. Start it with the same configuration file, `storage.data_dir` and `raft.node_id`.
4. If the node starts sealed, unseal it: `quicbaas barrier unseal --passphrase-stdin`. Under `seal.strategy: auto` a node unseals itself only with a TPM that is already provisioned for the seal; any other node uses the passphrase and starts sealed after every restart.
5. Wait until `/api/v1/health/ready` answers on the REST port.

The node keeps its data directory, so a Raft member rejoins as the same member with its log.

**Not supported:** a data migration command, a downgrade path, and a version check between the data on disk and the binary. To go back, restore the previous binary and the backup.

## A 3-node cluster

Upgrade one node at a time, so two of three hold the Raft quorum.

1. Upgrade one node as in [One node](#one-node).
2. Wait until all three nodes are ready before the next one.

The cluster runs mixed releases while this happens. **Not supported:** a stated rule for which releases may run together in one cluster; the formation, smoke and failover tests (`make integration-test-cluster`, `make integration-test-cluster-failover`) run three nodes of one build.

## On Kubernetes

The manifests in `deployments/kubernetes` do this for you:

1. Set `newTag` in `deployments/kubernetes/kustomization.yaml` to the new release and run `kubectl apply -k deployments/kubernetes`. The StatefulSet uses `updateStrategy: OnDelete`, so no pod changes yet.
2. Run `sh deployments/kubernetes/rolling-upgrade.sh`. It replaces the replicas one at a time, highest ordinal first, through the Eviction API, so the PodDisruptionBudget (`minAvailable: 2`) is enforced. It stops on a refused eviction, on replicas that are not ready within 5 minutes, and on a replacement that does not run the new revision. A replacement pod that starts sealed must be unsealed inside those 5 minutes, see [A sealed pod](kubernetes.md#a-sealed-pod).
3. After a stop, wait until all three replicas are ready and run the script again; it skips replicas already on the new revision.

See [Upgrades in the Kubernetes guide](kubernetes.md#upgrades).
