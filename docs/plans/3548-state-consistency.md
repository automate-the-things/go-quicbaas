# Plan: row #3548, state consistency

## Row
Design page under the row plan docs/plans/3548.md, answering three catalog/blob consistency findings from the review of PR #3734 (slice 1, lock-and-handler).

## Goal
Every write, delete and replica publish of the object-storage service leaves the catalog and the backend blobs in one of
two states after any failure or crash: the catalog names exactly the blobs that exist, or there is an orphan blob that no
catalog entry names and that a sweeper removes. No catalog entry names a missing blob, no blob is stranded for good, and
a state write commits only while its write guard stands, all arbitrated in go-qrdb, not in the process.

All line numbers below are at the PR head, 3e2e2cd2219aa3d30b282e08ae9e3f3bb621d056. `pkg/catalog/manager.go`,
`storage.go`, `kv.go`, `kv_qrdb.go` and `entry.go` are the same there as on main.

## Findings

### Finding 1: a failed blob delete strands the blob
Current code: `pkg/service/objectstorage.go:933`. DeleteObject removes the catalog entry first
(`pkg/service/objectstorage.go:913`, `s.catalogMgr.Delete`), then calls `backend.DeleteWithContext` for each location and,
on an error, only logs "failed to delete object from backend" (`pkg/service/objectstorage.go:938`).

Failure: the catalog delete commits; the backend delete of one location then fails (store unreachable, deadline), or
the process crashes between `:913` and `:933`. The blob is left in the backend with no catalog entry, tombstone or queue
naming it. Nothing ever finds it again, so the leak is permanent and grows with every failed delete.

Design: model step (c). The delete writes a tombstone (the entry with the existing `StatusDeleted`,
`pkg/catalog/entry.go:37`) by compare-and-swap on the version it read, deletes the blobs, then purges the tombstone by
compare-and-swap. A failure after the tombstone leaves the tombstone, which the sweeper finishes.

### Finding 3: the commit check is apart from the catalog commit
Current code: `pkg/service/objectstorage.go:485`. PutObject runs `objectscope.CommitCheck(ctx)`, the state backend's
`fence` (`pkg/statebackend/lock.go:165`, attached at `pkg/statebackend/handler.go:182`), and only afterwards calls
`s.catalogMgr.Put` (`pkg/service/objectstorage.go:491`) as a separate go-qrdb transaction.

Failure: the fence reads the guard record (`pkg/statebackend/lock.go:176`) and finds it equal to the holder's
(`:183`). The holder then stalls (GC pause, slow store) past the guard's expiry; a second request clears the expired
guard, takes it, and commits its own state. The first request resumes at `:491` and its catalog Put overwrites the
newer state. What is left is a catalog entry for the stale state, the newer state's blob as an orphan, and an apply that
believed it won. DeleteObject has the same gap between `pkg/service/objectstorage.go:907` and `:913`.

Design: model step (b). The guard record's current value becomes a compare of the catalog transaction that publishes
the entry, so the check and the commit are one go-qrdb transaction; a lost guard makes the transaction commit nothing.

### Finding 4: the replica publish compares no version
Current code: `pkg/catalog/worker_replication.go:264`. The replication worker publishes a replica through
`w.catalog.Update` with an updater that refuses when the current primary store, object ref or checksum differ from the
entry it copied (`pkg/catalog/worker_replication.go:265`).

Failure: `manager.Update` (`pkg/catalog/manager.go:266`) serialises callers with a process mutex (`:277`), re-reads the
entry and compares its version in the process (`:300`-`:306`), then calls `PutEntry` (`:312`), whose
`commitConditional` (`pkg/catalog/storage.go:159`) re-reads and retries on a store conflict. The version check
therefore holds only against writers in the same process. Node B updates the entry (tags, retention, a policy change, or
an overwrite that keeps the same primary ref and checksum, such as a rewrite of identical bytes) between node A's
re-read and its write; A's conflict retry rebuilds from B's entry but writes A's in-memory copy, so B's update is lost,
or A attaches a replica to an entry B has since changed. Left behind: a catalog entry that silently dropped another
node's update, and possibly a replica location for content the entry no longer describes.

Design: model step (d). The replica is published by compare-and-swap on the entry version the copy was read from; any
update on any node fails the publish, and the worker deletes the blob it copied.

## Model
One rule: a blob exists before any catalog entry names it and is removed only after no entry names it, and every catalog
change is a compare-and-swap on the entry's version inside one catalog transaction. The catalog's KV is go-qrdb
(`pkg/catalog/kv_qrdb.go:133`: `Apply` sends a batch as one go-qrdb transaction whose conditions are its compares), so
go-qrdb arbitrates every publish, on every node; the manager's process mutex (`pkg/catalog/manager.go:233`, `:277`)
stays as a local optimisation and arbitrates nothing.

The version compare needs a new storage method, `Storage.CompareAndPutEntry(ctx, entry, expectedVersion)` and
`Storage.CompareAndDeleteEntry(ctx, key, expectedVersion)` (new, in `pkg/catalog/storage.go`), and the manager's
`CatalogManager.PutIfVersion` and `DeleteIfVersion` (new). Each builds one `KVBatch` with `expectStored` on the raw
entry carrying the expected version (absent when the expected version is 0) and applies it once: a `*KVConflictError`
is returned as `ErrVersionConflict` (new), never retried by rebuilding. `KVBatch` and `KV.Apply`
(`pkg/catalog/kv.go:41`) already carry the conditions; no go-qrdb change is needed for (a), (c) and (d).

(a) Write. PutObject: 1. write the blob under a fresh object ref (backend arbitrates nothing; the ref is unique);
2. read the current entry and its version v (0 when absent); 3. one catalog transaction: compare version = v, put the new
entry at v+1; if an entry was replaced, its locations go into a tombstone record under a new key
`tombstone/<key>/<v>` in the same transaction. Crash after 1: an orphan blob. Conflict or crash at 3: nothing committed,
the new blob is an orphan; PutObject deletes it best effort and the sweeper removes it otherwise. After 3: published.
The only failure residue is an orphan blob.

(b) Write guard. When ctx carries a guard (a new `objectscope.WithCommitGuard(ctx, key, value)` replacing the check
function), step 3 of (a), and step 1 of (c), add the compare "key holds value" to the same transaction. Check and commit
are one go-qrdb transaction: a guard cleared or retaken by another request at any instant before the commit fails the
compare, and nothing is published. Crash anywhere: as in (a). The fence function stays for the expiry test, which is
local and runs before the transaction; the store compare is what arbitrates. This needs the guard record and the catalog
entry in one go-qrdb transaction; see Open questions 1.

(c) Delete. 1. Read the entry at version v; 2. one catalog transaction (with the guard compare of (b) when present):
compare version = v, put the entry as `StatusDeleted` at v+1 (the tombstone); reads treat a tombstone as not found;
3. delete every location's blob; 4. one catalog transaction: compare version = v+1, delete the entry. Crash after 2 or
a failed blob delete at 3: the tombstone stays and names every blob; DeleteObject returns success to the caller (the
object is gone for every reader) and the sweeper finishes it. Crash after 3: a tombstone naming no blob, which the
sweeper purges. A put that races 2 fails its compare; a put after 2 compares against the tombstone's version and
replaces it, its replaced locations going into a `tombstone/` record as in (a).

Sweeper (new, `pkg/catalog/worker_sweeper.go`, a worker beside the replication worker): A. for each entry in
`StatusDeleted` and each `tombstone/` record, delete the named blobs, then delete the record by compare-and-swap on its
version; B. list each backend (`objectstore.Store.ListWithContext`) and delete each blob older than the grace period
that no entry, replica or tombstone names. The grace period exceeds the longest PutObject (blob write to publish), so a
blob between steps 1 and 3 of (a) is never swept. Both passes are idempotent; two nodes sweeping at once only repeat a
delete, since the record purge is a compare-and-swap.

(d) Replicate. 1. Read the entry at version v and its primary blob; 2. write the copy under a fresh ref in the target;
3. one catalog transaction: compare version = v, put the entry with the replica added at v+1. Any update on any node
since step 1 fails the compare: the worker deletes the copy and requeues the key. Crash after 2: an orphan, swept.
After 3: published.

## Tests
- `pkg/catalog` (no tag): `TestStorage_CompareAndPutEntry_VersionConflictCommitsNothing`,
  `TestStorage_CompareAndPutEntry_NoRetryOnConflict`, `TestStorage_CompareAndDeleteEntry_VersionConflict`.
- `pkg/service` (no tag), finding 1: `TestDeleteObject_BlobDeleteFailureLeavesTombstone` (a failing backend delete
  leaves a `StatusDeleted` entry naming the blob; GetObject answers not found),
  `TestDeleteObject_PurgesTombstoneAfterBlobs`, `TestSweeper_FinishesTombstoneAndOrphans` (one tombstone, one orphan
  older than the grace period and one younger; the first two are removed, the young one stays).
- `pkg/service` (no tag), finding 3: `TestPutObject_GuardLostBeforeCommitStoresNothing` (the guard record changes after
  the fence passes and before the transaction; the catalog keeps the old entry and the new blob is deleted),
  `TestDeleteObject_GuardLostBeforeCommitDeletesNothing`, `TestPutObject_ConcurrentPutOneWins`.
- `pkg/statebackend` (no tag), finding 3: `TestHandler_ExpiredHolderWriteRefused` (two holders over one store; the stale
  holder's POST is refused and the newer state is read back).
- `pkg/catalog` (no tag), finding 4: `TestReplication_ConcurrentUpdateOtherNodeFailsPublish` (two managers over one KV,
  standing in for two nodes; an update through the second between copy and publish fails the publish and the copy is
  deleted), `TestReplication_PublishKeepsOtherUpdate`.
- `test/integration/cluster` (tag `integration`), finding 4: `TestCluster_ReplicaPublishLosesToConcurrentUpdate` (three
  nodes over one go-qrdb cluster; a tag update on one node races a replica publish on another; the tags survive and no
  replica names content the entry no longer has).

## Slices
One commit each, in order, on the row branch after PR #3734.

### Slice 1: catalog-compare-and-swap
After: PR #3734
Blocked by: none
Issue: none
Files: `pkg/catalog/storage.go`, `manager.go`, `errors.go`, and their `_test.go` files.
Tests: `TestStorage_CompareAndPutEntry_*`, `TestStorage_CompareAndDeleteEntry_*` (unit).

### Slice 2: replication-publish
After: slice 1
Blocked by: none
Issue: none
Files: `pkg/catalog/worker_replication.go`, `worker_replication_source_test.go`; `test/integration/cluster/replica_publish_test.go` (new).
Tests: `TestReplication_ConcurrentUpdateOtherNodeFailsPublish`, `TestReplication_PublishKeepsOtherUpdate` (unit);
`TestCluster_ReplicaPublishLosesToConcurrentUpdate` (tag `integration`).

### Slice 3: put-and-guard
After: slice 2
Blocked by: Open question 1
Issue: none
Files: `pkg/internal/objectscope/objectscope.go`, `pkg/service/objectstorage.go`, `pkg/statebackend/handler.go`, `lock.go`, and their `_test.go` files.
Tests: `TestPutObject_GuardLostBeforeCommitStoresNothing`, `TestDeleteObject_GuardLostBeforeCommitDeletesNothing`,
`TestPutObject_ConcurrentPutOneWins`, `TestHandler_ExpiredHolderWriteRefused` (unit).

### Slice 4: tombstone-delete-and-sweeper
After: slice 3
Blocked by: Open question 2
Issue: none
Files: `pkg/service/objectstorage.go`, `pkg/catalog/worker_sweeper.go` (new), `worker_manager.go`, `key.go`, and their `_test.go` files.
Tests: `TestDeleteObject_BlobDeleteFailureLeavesTombstone`, `TestDeleteObject_PurgesTombstoneAfterBlobs`,
`TestSweeper_FinishesTombstoneAndOrphans` (unit).

## Risks
- A version compare without rebuild turns today's silent retries into conflicts: callers of `Update` that expect
  last-writer-wins (re-encryption, archive workers) keep `Update`; only the publishes named here move to the new methods.
- The orphan pass lists whole backends; on a large store it is paged and rate limited, and a wrong grace period deletes a
  blob mid-PutObject. The grace period is bounded below by the PutObject deadline, checked at start.
- Tombstones make every read path treat `StatusDeleted` as absent; a missed read path would serve a deleted object.

## Options not taken
- Catalog first, then blob (pending entry): a crash leaves an entry naming a missing blob, the state this model forbids.
- A process mutex or `pkg/lease` around put and delete: it does not hold across nodes; go-qrdb already arbitrates.
- A two-phase commit across backend and catalog: backends have no prepare step, and an orphan blob is a cheap residue.
- Retrying a failed blob delete inline: it bounds nothing across a crash; the tombstone does.

## Out of scope
Finding 2 of the review, object versions or history, go-objstore changes, any change to go-qrdb or go-xkms, and the
row's other slices in docs/plans/3548.md.

## Open questions
1. The guard compare of (b) needs the guard record and the catalog entry in one go-qrdb transaction. The guard lives in
   the server's guarded store under `statebackend/guard/` (`pkg/statebackend/lock.go:76`) and the catalog under the
   `__sys:catalog/` namespace (`pkg/catalog/kv_qrdb.go:27`); the catalog's `KVCondition` keys are always namespaced, and
   the two may be different go-qrdb clients. Options: (a) a `KVCondition` flag for a key outside the namespace (new),
   valid only when both are on the same go-qrdb client, the node refusing to serve the endpoint otherwise; (b) keep the
   guard record under the catalog namespace, written through the catalog KV; (c) keep the fence apart and accept the
   window. Recommendation: (b), which needs no condition outside the catalog and holds on embedded and remote go-qrdb alike.
2. The sweeper's blob age. Replica refs carry a creation time (`pkg/catalog/worker_replication.go:240`); the source of
   a primary blob's age is not settled. Options: (a) the modified time `ListWithContext` returns, where the backend
   reports one; (b) a creation time in every new object ref. Recommendation: (b), which is backend independent; blobs
   with an older ref format are swept only through tombstones.
