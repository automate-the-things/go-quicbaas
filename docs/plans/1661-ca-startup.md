# Start-up of the cluster CA (#1661)

This page states what each start-up of a cluster CA node reads, checks and serves,
and how it refuses. Code for #1661 follows this table. "Shard" means the replicated
cluster CA shard (its `cluster-ca-certs/` prefix holds the hierarchy). "Truststrap
root" means the root that cluster enrollment fetched through truststrap and cached
on this node. "Local store" means this node's certificate store.

## The table

| Case | What is read | What is checked against what | What is served meanwhile | Typed refusal |
|---|---|---|---|---|
| Fresh node (bootstraps the cluster) | Staged hierarchy file written by cluster enrollment; local store (empty) | The staged set is complete, chains, holds the truststrap root, and certifies the runtime signing keys. All checks run before the first write | Nothing until every check passes. Then the listeners serve the runtime TLS config. Client trust: the hierarchy. CSR signing: on | `ErrCAStoreUnloadable` wrapping `errClusterCAStagedIncomplete` or `errClusterCAHierarchyNotAuthenticated` |
| Restart | Local store; shard; truststrap root | Local root equals the truststrap root. Local intermediate equals the shard's. Both chain and certify the signing keys | Nothing until every check passes. Then as for a fresh node | `ErrCAStoreUnloadable` (cause: conflict, not authenticated, or unreadable) |
| Joiner | Truststrap root (during enrollment); then the shard, after the node has joined; local store (empty) | The shard's intermediate passes x509 path verification with the truststrap root as the only root, at the current time: CA, cert-sign usage, path length. The shard's root must equal the truststrap root | Nothing until the intermediate is adopted. Then as for a fresh node | `ErrClusterCAIntermediateNotChained` (new). `ErrClusterCAShardHierarchyMissing` (new) when the shard holds no hierarchy. The join fails |
| Sealed | Enrollment material (transport cert, truststrap root); operator TLS files. Not the local store, not the shard, not the generated CA-chain file | The operator cert and key load. The truststrap root is present | Sealed listeners only (barrier, ceremony, health). Server cert: the operator's, else the enrollment cert. Client trust: the operator's client CA plus the truststrap root. CSR signing: off (fails closed) | `errClusterCASealedNoListenerCredentials` when the node has neither credential |
| Unsealed (after a sealed boot, or auto-unseal) | As for a restart, or for a joiner when the local store is empty | As for a restart or a joiner | Sealed listeners are already torn down. Full listeners start only after the checks pass | As for a restart or a joiner |
| Store unreadable | Local store (read fails, or the store holds part of the hierarchy) | None: a read error is never treated as "absent" | Nothing. No listener and no trust source. No new CA is created over it | `ErrCAStoreUnloadable` |
| Hierarchy conflict | Local store, plus the staged set or the shard | A certificate held for an identity differs from the candidate for that identity | Nothing. The store is left as it was | `ErrCAStoreUnloadable` wrapping `errClusterCAHierarchyConflict` |

## Order of steps

- **Fresh node:**
  1. Cluster enrollment pre-stages the hierarchy and writes the staged file.
  2. The qrdb node starts.
  3. Check the staged set as a whole.
  4. Write it to the local store.
  5. Write the hierarchy to the shard (only this node writes it).
  6. Resolve the runtime keystore.
  7. Load the CA.
  8. Write the server cert and the CA-chain file.
  9. Publish the TLS config.
  10. Bind the ceremony CA.
- **Restart:**
  1. The qrdb node starts (unsealed).
  2. Read the local store. A read error refuses.
  3. Read the shard's hierarchy.
  4. Compare the local root with the truststrap root.
  5. Compare the local intermediate with the shard's.
  6. Resolve the runtime keystore.
  7. Load the CA (never create).
  8. Publish the TLS config and bind the ceremony CA.
- **Joiner:**
  1. Run enrollJoiner: fetch the truststrap root, enroll by ACME, verify the leaf against the root, cache the identity, and build the transport cert.
  2. The qrdb node starts and joins with that transport cert.
  3. Read the hierarchy from the shard.
  4. Verify the intermediate against the truststrap root.
  5. Store the root and the intermediate locally.
  6. Resolve the runtime keystore.
  7. Load the CA.
  8. Publish the TLS config and bind the ceremony CA.
- **Sealed:**
  1. Build the sealed TLS config from the operator or enrollment credentials.
  2. Serve the sealed window.
  3. Unseal.
  4. Tear down the sealed listeners.
  5. Run the restart or joiner steps.
  6. Publish the TLS config and bind the ceremony CA.

**The joiner rule (decided).** Bootstrap already writes the CA hierarchy to the shard.
The joiner joins on the root it got through truststrap. After that, it takes the
intermediate from the shard. It verifies that intermediate against the truststrap
root before it adopts it. An intermediate that does not chain to that root is
refused, and the join fails with a typed error. go-xkms does not change.

**Which enrollJoiner step runs after the shard is readable: none.** Every enrollJoiner
step runs before the qrdb node starts: the truststrap fetch, the ACME enrollment, the
leaf check, the identity cache and the transport cert. The node needs that cert to
join, so no step can wait for the shard. The tpm-kek secret fetch runs before the
node starts too. Reading the shard and adopting the intermediate are go-quicbaas
steps in CA start-up. They run after the node has joined and is unsealed.

## Open points from the last review

1. **A sealed cluster signing officer CSRs for the Shamir ceremony.** The table keeps
   CSR signing off while the node is sealed: the CA keys are in the barrier and the
   node cannot reach them. **Open: needs a decision** on whether the ceremony needs
   officer certs before unseal. If it does, decide who signs them (an unsealed peer,
   or a ceremony-only key).
2. **Can a sealed listener trust the generated CA-chain file as a client trust source?**
   No. This node wrote that file from a store it has not checked yet. The sealed
   listener trusts only the operator's client CA and the truststrap root.
3. **Concurrent start-ups publishing CA certs.** Only the node that bootstraps the
   cluster writes the hierarchy to the shard, and a cluster has one such node.
   Restarts and joiners only read the shard. The local store is node-private, so no
   start-up writes to another node's state.
4. **Fresh enrollment waiting for a quorum that enrollment creates.** No enrollJoiner
   step reads the shard. The shard is read only after the node runs and has joined,
   so a joiner's own vote counts toward quorum. A one-node cluster gaining its second
   member does not deadlock.
5. **Staged certs committed before the hierarchy conflict check.** Every check runs on
   the whole staged set before the first write. A write that fails part-way leaves
   held certificates that equal the staged ones. The next boot re-checks the whole
   set against them and completes the write. The staged file is kept until the store
   holds the whole hierarchy.
6. **A damaged local hierarchy published before it is refused.** Nothing local is
   ever published to the shard. On every path, the checks run before these steps:
   the runtime keystore is resolved, the CA-chain file is written, and the TLS config
   is published.
7. **Scope of the replicated hierarchy store.** The store is the `cluster-ca-certs/`
   prefix of the cluster CA shard. It holds the root and the cluster intermediate
   certificates (public material only). It holds no keys and no leaves. Bootstrap
   writes it once and every node reads it. It is never a client trust source by itself.
8. **The enrollment cert check versus what TLS clients accept.** The joiner checks
   the intermediate with x509 path verification (the check a TLS client runs), with
   the truststrap root as the only root. A byte-equal anchor match is not enough. The
   root itself is compared byte-equal with the truststrap root. **Open: needs a
   decision** on which extended key usages the intermediate must allow, if it
   restricts any.

## Where today's code (b62f5790…) differs from the table

- The joiner adopts the intermediate from its go-xkms enrollment chain, not from the
  shard. A code comment says go-quicbaas keeps no replicated copy, which contradicts
  the decided rule.
- The hierarchy is accepted if any of its certificates is byte-equal to an anchor.
  The intermediate never gets x509 path verification against the truststrap root.
- The runtime keystore (which may write to the shard) is resolved before the local
  checks run.
- A restart does not compare the local intermediate with the shard's copy.
- A sealed node binds the ceremony CA with no CA. It only logs a warning, so officer
  CSR signing fails closed without a typed refusal.
- The sealed listeners serve the generated API cert left from an earlier boot. That
  cert is read from disk without a check against the truststrap root.
- The joiner refusals the table names (`ErrClusterCAIntermediateNotChained`,
  `ErrClusterCAShardHierarchyMissing`) do not exist. Conflict and anchor failures are
  unexported causes wrapped in `ErrCAStoreUnloadable`.
