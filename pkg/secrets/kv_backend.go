// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/id"
)

// kvEntry is the on-disk representation of a single secret version.
type kvEntry struct {
	Path      string            `json:"path"`
	Data      map[string][]byte `json:"data"`
	Metadata  map[string]string `json:"metadata,omitempty"`
	Version   int               `json:"version"`
	Deleted   bool              `json:"deleted"`
	Destroyed bool              `json:"destroyed"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
	DeletedAt *time.Time        `json:"deleted_at,omitempty"`
	// CreatedBy is the authenticated principal that minted this version.
	CreatedBy string `json:"created_by,omitempty"`
	// Pruned marks a record retention reduced to a tombstone: its payload is
	// gone and it reads as absent, while its timestamps stay history.
	Pruned bool `json:"pruned,omitempty"`
	// Prev is the version the current pointer held when the writer reserved
	// this record, i.e. the version this record replaces once published. It
	// is 0 for a lifetime's first record and for records written before the
	// field existed.
	Prev int `json:"prev,omitempty"`
	// First marks the record a writer reserved over an absent pointer: the
	// first record of a new lifetime. Its Prev is 0 because nothing came
	// before it, which a legacy record without Prev cannot prove, so a
	// record below it is a losing first write's reservation, not history.
	First bool `json:"first,omitempty"`
}

// kvCurrentEntry tracks the current version and soft-delete state of a path.
type kvCurrentEntry struct {
	Version   int        `json:"version"`
	Deleted   bool       `json:"deleted"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	// Generation names the path's lifetime: drawn when the pointer is first
	// published and carried by every later write, so a path destroyed and
	// recreated to the same version has another pointer, and a guarded
	// write that observed the old lifetime loses its CAS. Pointers written
	// before it existed carry none, which a recreation also changes.
	Generation string `json:"generation,omitempty"`
	// PruneFloor is the lowest version a guarded prune left readable: every
	// version below it was claimed by that prune and reads as absent,
	// whether or not its record has been reclaimed yet. Writers carry it
	// forward with the rest of the pointer.
	PruneFloor int `json:"prune_floor,omitempty"`
}

// newPointerGeneration draws a fresh path lifetime for kvCurrentEntry.
func newPointerGeneration() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", &SecretsCauseError{Message: "draw pointer generation", Cause: err}
	}
	return hex.EncodeToString(b[:]), nil
}

// KVStoreWriter is the subset of the qrdb KVStore interface needed by KVBackend.
// This avoids importing the kvstore package directly from the secrets package.
// A missing key is reported either as (nil, nil) or as an error satisfying
// pkg/errors.IsNotFound — the backend treats both as ABSENCE. Every other
// error is a store failure and is never read as absence.
type KVStoreWriter interface {
	Put(ctx context.Context, key string, value []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
	Delete(ctx context.Context, key string) error
	Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error
	List(ctx context.Context, prefix string) ([]string, error)
}

// guardedKVStore is the OPTIONAL storage-arbitration capability
// (go-quicbaas#120, owner-ruled 2026-08-24): stores whose guarded verbs
// evaluate their condition INSIDE the storage engine — across every process
// sharing the store — let the backend make its pointer writes conditional.
// Discovered by type assertion on the injected KVStoreWriter, the
// established capability pattern; a wrapper that wants to carry the
// capability must FORWARD these verbs explicitly to a store that truly
// arbitrates them — emulating them wrapper-side (check-then-act over the
// base verbs) would claim an atomicity the store does not provide.
type guardedKVStore interface {
	// PutIfAbsent stores value only when key is absent, atomically.
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	// CompareAndDelete removes key only while it still holds expected.
	CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
	// CompareAndSwap replaces key's value with next only while it still
	// holds expected, atomically; an absent key stays absent.
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
}

// casKVStore is the compare-and-swap verb the EncryptedBackend's history
// rewrites use when the store offers it (the backend keeps a path's versions
// in one key). A conditional write or a prune also needs PutIfAbsent
// (historyGuardedKVStore). pkg/kvstore.Store offers CAS without it.
type casKVStore interface {
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
}

const (
	// kvBackendKeyPrefix is the root prefix for all secrets in the KV store.
	kvBackendKeyPrefix = "_qb/secrets/"

	// kvBackendType is the type identifier for this backend.
	kvBackendType = "internal"
)

// KVBackend implements secrets.Backend over a qrdb KVStore. Secrets are
// stored as versioned JSON entries so that version history, soft-delete,
// and rollback all work without an external database.
//
// CONCURRENCY CONTRACT (stated, not assumed — reviews 980/#120 ruling):
// within one process, process-global path-striped locks serialize every
// write path. ACROSS processes the backend discovers the store's guarded
// verbs (guardedKVStore) and arbitrates EVERY pointer write at the storage
// layer, conditional on the exact generation the writer observed: a path's
// first publish is conditional-on-absent, every pointer update (Store, soft
// Delete, Rollback) is a compare-and-swap against the raw pointer bytes the
// writer read, and Destroy's pointer delete is a compare-and-delete against
// them. A writer whose observation went stale fails closed with
// ErrWriteConflict, unreserves any version entry it reserved, and leaves the
// winner's acknowledged write standing. On a store WITHOUT the guarded verbs
// the pointer write is an unconditional put: deploy exactly one writer
// process per shared secrets store.
//
// Key layout:
//
//	_qb/secrets/<path>/current   → kvCurrentEntry (current version pointer)
//	_qb/secrets/<path>/v/<N>     → kvEntry (version N data)
type KVBackend struct {
	store KVStoreWriter

	// writeLocks replaces the process-wide kvWriteLocks when set: a test
	// gives each backend its own stripes, as two processes would have, so
	// only the store's guarded writes arbitrate between them.
	writeLocks *[32]sync.Mutex
}

// kvWriteLocks serialises writes per secret path, PROCESS-WIDE. Package-level
// rather than a field, because a per-instance mutex only coordinates callers
// holding the same *KVBackend: two backends over one shared store held
// disjoint locks, so a Store racing a Destroy could interleave with its
// version/pointer sequence and leave a current pointer referencing deleted
// data. One process, one registry — every KVBackend instance contends on the
// same stripes, keyed by path. IN-PROCESS ARBITRATION IS COMPLETE HERE:
// process-global stripes cover all four write paths. CROSS-NODE arbitration
// for the secrets plane has never existed on any write path — the
// KVStoreWriter port carries no conditional write, and clustered quicbaasd
// deployments using this persistent backend are exposed today independent
// of the SDLC module — and is tracked as go-quicbaas#120 (storage-level write
// arbitration; guarded-verb CAS, tombstones and leases are the open design
// space there).
var kvWriteLocks [32]sync.Mutex

// lockKVPath returns the process-wide stripe lock for a secret path. Striped:
// two paths may share a stripe and serialise harmlessly; one path never spans
// two stripes.
func lockKVPath(path string) *sync.Mutex {
	return &kvWriteLocks[id.HashString(path)%uint64(len(kvWriteLocks))]
}

// lockPath returns the write lock this backend takes for a path: the
// process-wide stripe, or the backend's own when writeLocks is set.
func (b *KVBackend) lockPath(path string) *sync.Mutex {
	if b.writeLocks == nil {
		return lockKVPath(path)
	}
	return &b.writeLocks[id.HashString(path)%uint64(len(b.writeLocks))]
}

// nextVersionNumber allocates the next version for a path: one past the
// highest version visible ANYWHERE — the version keyspace (orphans from a
// crashed destroy included) joined with the pointer's count (the floor for
// legacy data whose keys may already be gone).
//
// THE ALLOCATION RULE IS THE CONCURRENCY FIX (ruled 2026-08-23): version
// numbers are NEVER REUSED while any evidence of them remains. Deriving from
// the pointer alone let a writer that observed a destroy's deleted pointer
// restart at version 1 — a number sitting in that destroy's pre-enumerated
// delete set, so the acknowledged write was swept and the fresh pointer
// referenced nothing. Keyspace-derived allocation makes the enumerated set
// and any concurrent acknowledged write DISJOINT BY CONSTRUCTION, across
// processes, with no lock: whatever survives to be scanned pushes the next
// number past it. The stripes still order writers in-process; what remains
// cross-node is pointer-write ordering only (go-quicbaas#120).
func (b *KVBackend) nextVersionNumber(ctx context.Context, path string, pointerCount int) (int, error) {
	highest := pointerCount
	prefix := kvBackendKeyPrefix + path + "/v/"
	if err := b.store.Scan(ctx, prefix, func(key string, _ []byte) error {
		rest := strings.TrimPrefix(key, prefix)
		if rest == "" || strings.ContainsFunc(rest, func(r rune) bool { return r < '0' || r > '9' }) {
			return nil
		}
		if n, convErr := strconv.Atoi(rest); convErr == nil && n > highest {
			highest = n
		}
		return nil
	}); err != nil {
		return 0, &SecretsCauseError{Message: "allocate version: enumerate keyspace", Cause: err}
	}
	// REFUSE TO WRAP (review 977): highest+1 past the integer ceiling goes
	// negative, and a negative version key is invisible to every scan —
	// the write would be acknowledged into a hole in the history.
	if highest == math.MaxInt {
		return 0, ErrVersionSpaceExhausted
	}
	return highest + 1, nil
}

// NewKVBackend creates a KVBackend backed by the given KVStoreWriter.
func NewKVBackend(store KVStoreWriter) *KVBackend {
	return &KVBackend{store: store}
}

// Store saves a secret at the specified path, creating a new version.
func (b *KVBackend) Store(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) error {
	_, err := b.StoreVersion(ctx, path, data, metadata)
	return err
}

// StoreVersion saves a secret as Store does and returns the version it
// allocated and published.
func (b *KVBackend) StoreVersion(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	return b.storeVersion(ctx, path, nil, data, metadata)
}

// StoreVersionIfCurrent stores a new version only while expected is the
// path's current, undeleted version; otherwise it stores nothing and returns
// ErrWriteConflict wrapping a *StaleVersionError. The check and the
// publication are one storage-level decision: the pointer is published with
// CompareAndSwap against the pointer the check read, so a write by any node
// between them refuses this one.
func (b *KVBackend) StoreVersionIfCurrent(ctx context.Context, path string, expected ReadVersion, data map[string][]byte, metadata map[string]string) (int, error) {
	if expected.Version <= 0 {
		return 0, staleReadError(expected, 0, false, false)
	}
	if _, guarded := b.store.(guardedKVStore); !guarded {
		return 0, errUnguardedConditionalWrite()
	}
	return b.storeVersion(ctx, path, &expected, data, metadata)
}

// StoreVersionIfAbsent stores a new version only while path has no current,
// undeleted record. The absence check and the pointer publication are one
// compare-and-swap, so of two writers that both observed the path absent
// only one publishes; the other gets ErrWriteConflict. A store without
// compare-and-swap is refused.
func (b *KVBackend) StoreVersionIfAbsent(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	if _, guarded := b.store.(guardedKVStore); !guarded {
		return 0, errUnguardedConditionalWrite()
	}
	return b.storeVersion(ctx, path, absentRead(), data, metadata)
}

// storeVersion is StoreVersion, conditional on the current version when
// expected is positive.
func (b *KVBackend) storeVersion(ctx context.Context, path string, expected *ReadVersion, data map[string][]byte, metadata map[string]string) (int, error) {
	if path == "" {
		return 0, ErrInvalidPath
	}
	if len(data) == 0 {
		return 0, ErrEmptyData
	}

	lock := b.lockPath(path)
	lock.Lock()
	defer lock.Unlock()

	cur, observedRaw, err := b.loadCurrentRaw(ctx, path)
	if err != nil {
		return 0, err
	}
	if expected != nil && expected.absent {
		// The pointer CAS below publishes only over the observed raw
		// pointer, so a writer that published after this check loses.
		if observedRaw != nil && !cur.Deleted {
			return 0, staleReadError(*expected, cur.Version, false, true)
		}
	} else if expected != nil {
		if cur.Version != expected.Version || cur.Deleted {
			return 0, staleReadError(*expected, cur.Version, cur.Deleted, false)
		}
		// The lifetime must be the one the writer observed: a destroy and
		// recreation renews it, and the pointer CAS below holds it.
		if cur.Generation != expected.Lifetime {
			return 0, staleReadError(*expected, cur.Version, false, true)
		}
		// The number matched; the record must be the one read. A destroyed
		// and recreated path restarts its numbering, and only the content
		// tells the two records apart here. The pointer's generation, which
		// a recreation renews, carries the check to the CAS below: a
		// destroy and recreate after this read changes the pointer's bytes.
		storedData, storedMetadata, getErr := b.getVersion(ctx, path, cur.Version)
		if getErr != nil {
			if errors.Is(getErr, ErrVersionNotFound) || errors.Is(getErr, ErrVersionDestroyed) {
				return 0, staleReadError(*expected, cur.Version, false, true)
			}
			return 0, getErr
		}
		if !expected.holds(storedData, storedMetadata) {
			return 0, staleReadError(*expected, cur.Version, false, true)
		}
	}
	if observedRaw == nil {
		generation, genErr := newPointerGeneration()
		if genErr != nil {
			return 0, genErr
		}
		cur.Generation = generation
	}

	now := time.Now()
	createdBy := auth.PrincipalFromContext(ctx)
	prev := cur.Version
	first := observedRaw == nil
	nextVer, err := b.allocateAndReserve(ctx, path, cur.Version, func(version int) *kvEntry {
		return &kvEntry{
			Path:      path,
			Data:      data,
			Metadata:  metadata,
			Version:   version,
			CreatedAt: now,
			UpdatedAt: now,
			CreatedBy: createdBy,
			Prev:      prev,
			First:     first,
		}
	})
	if err != nil {
		return 0, err
	}

	// Update the current pointer — and UNRESERVE ON FAILURE (review 995):
	// a publication the pointer guard refuses (or a failed write) must not
	// strand the reserved version entry, which holds credential material a
	// resumable destroy would otherwise be the only thing to collect. The
	// unwind is best-effort-with-record: a failed delete returns BOTH
	// errors, and the entry's identity is in them for the operator.
	cur.Version = nextVer
	cur.Deleted = false
	cur.DeletedAt = nil
	if err := b.writeCurrent(ctx, path, cur, observedRaw); err != nil {
		if delErr := b.store.Delete(ctx, versionKey(path, nextVer)); delErr != nil && !qberrors.IsNotFound(delErr) {
			return 0, errors.Join(err, &SecretsCauseError{
				Message: "unreserve version " + strconv.Itoa(nextVer) + " after failed publication", Cause: delErr})
		}
		return 0, err
	}
	return nextVer, nil
}

// PruneVersions deletes every version entry of path numbered at or below the
// current version minus keep. Version numbers come from the current pointer
// and the highest entry, so a pruned number is never reused, and the gaps it
// leaves are the ones ListVersions already skips. Deleting only entries older
// than the pointer this read makes a concurrent write harmless: it adds a
// newer version, never one this prune removes.
func (b *KVBackend) PruneVersions(ctx context.Context, path string, keep int) (int, error) {
	return b.pruneVersions(ctx, path, keep, nil)
}

// PruneVersionsIfCurrent prunes as PruneVersions does only while the path's
// current record is expected. The check is part of the prune's guarded
// mutation: the prune claims the versions it removes by a compare-and-swap
// of the very pointer it checked, recording them below the pointer's prune
// floor, so a write that lands after the check (another node's retention
// policy) fails that swap and the prune removes nothing, and a write that
// lands after the claim follows a prune that already took effect.
func (b *KVBackend) PruneVersionsIfCurrent(ctx context.Context, path string, expected ReadVersion, keep int) (int, error) {
	return b.pruneVersions(ctx, path, keep, &expected)
}

func (b *KVBackend) pruneVersions(ctx context.Context, path string, keep int, expected *ReadVersion) (int, error) {
	if path == "" {
		return 0, ErrInvalidPath
	}
	if keep < 1 {
		return 0, ErrVersionMustBePositive
	}

	// EVERY PRUNE DELETE IS A COMPARE-AND-DELETE of the exact record the scan
	// read. The stripe lock is per process: on another node a Destroy can
	// remove this history and a Store recreate version 1 between the scan
	// and the delete, and an unconditional delete would then remove that
	// acknowledged version while its pointer remains. A store that cannot
	// arbitrate the delete cannot prune.
	g, guarded := b.store.(guardedKVStore)
	if !guarded {
		return 0, &SecretsSentinelCauseError{Sentinel: ErrPruneUnsupported,
			Cause: errors.New("the backing store has no compare-and-delete to arbitrate the prune")}
	}

	lock := b.lockPath(path)
	lock.Lock()
	defer lock.Unlock()

	cur, curRaw, err := b.loadCurrentRaw(ctx, path)
	if err != nil {
		return 0, err
	}
	if cur.Version == 0 {
		if expected != nil {
			return 0, staleReadError(*expected, 0, false, false)
		}
		return 0, ErrSecretNotFound
	}
	if expected != nil {
		if cur.Version != expected.Version || cur.Deleted {
			return 0, staleReadError(*expected, cur.Version, cur.Deleted, false)
		}
		// A recreated path has another lifetime, held by the pointer CAS
		// that claims the pruned versions.
		if cur.Generation != expected.Lifetime {
			return 0, staleReadError(*expected, cur.Version, false, true)
		}
		storedData, storedMetadata, getErr := b.getVersion(ctx, path, cur.Version)
		if getErr != nil {
			return 0, getErr
		}
		if !expected.holds(storedData, storedMetadata) {
			return 0, staleReadError(*expected, cur.Version, false, true)
		}
	}
	if cur.Version <= keep {
		return 0, nil
	}
	records, err := b.scanVersionRecords(ctx, path, cur.Version)
	if err != nil {
		return 0, &SecretsCauseError{Message: "prune versions: enumerate keyspace", Cause: err}
	}
	// RETENTION COUNTS COMMITTED LIVE RECORDS, NOT VERSION NUMBERS. The
	// history can be sparse: a writer that loses publication removes its
	// reservation, so versions 1 and 3 can be the only records under a
	// pointer at 3, and a floor of cur.Version-keep would delete version 1
	// with keep=2 and leave no rollback target. Nor is every record history:
	// a writer that has reserved a version but not yet published its pointer
	// holds a record that may still be unwound, and counting it would let
	// this prune remove the rollback target it displaced. So the committed
	// records are found by walking the pointer's chain: from cur.Version
	// through each record's Prev (the version it replaced), following
	// tombstones too, stopping at an absent record or at a Prev that does not
	// descend. A record whose Prev is 0 is a lifetime's first record or was
	// written before Prev existed; every live record below it counts as
	// committed, the old rule for those records. The newest keep committed
	// live records are retained; a tombstone is no rollback target, so it
	// never counts toward keep. Every record below the oldest retained one
	// is in the delete set, including a reservation never published: its
	// pointer CAS expects a version the pointer has since moved past, so it
	// can never publish, and its writer's unwind tolerates NotFound.
	// Uncommitted records at or above the oldest retained one are neither
	// counted nor deleted.
	committed := committedVersions(records, cur.Version)
	var live []kvVersionRecord
	for _, r := range records {
		if !r.destroyed && committed[r.version] {
			live = append(live, r)
		}
	}
	if len(live) < keep {
		return 0, nil
	}
	oldestRetained := live[len(live)-keep].version
	// THE EARLIEST RECORD IS THE SECRET'S CREATION TIME. Listings derive
	// created_at from the earliest version's CreatedAt, so deleting that
	// record would move the creation time forward to the oldest survivor.
	// It is pruned to a tombstone instead (payload dropped, timestamps
	// kept), as the memory and encrypted backends prune; every later
	// record below the retained set is deleted outright, so the history
	// stays bounded at keep live records plus one tombstone. The creation
	// record is the earliest COMMITTED one: a reservation below it was made
	// by a writer that lost the first publication (or died before it), was
	// never the secret's, and is deleted with the rest.
	earliest := 0
	for _, r := range records {
		if committed[r.version] {
			earliest = r.version
			break
		}
	}
	var doomed []kvVersionRecord
	for _, r := range records {
		if r.version >= oldestRetained {
			break
		}
		if r.version == earliest && r.destroyed {
			continue // already this lifetime's creation tombstone
		}
		doomed = append(doomed, r)
	}
	// Newest first: a concurrent recreation that this prune loses to is
	// detected by the first refused delete, as before.
	sort.Slice(doomed, func(i, j int) bool { return doomed[i].version > doomed[j].version })
	// THE SCAN MUST BELONG TO THE LIFETIME THE CEILING WAS READ IN. Another
	// node can destroy the path and recreate version 1 between loadCurrent
	// and the scan; the scan then captures the new lifetime's records under
	// the old ceiling, and a compare-and-delete against those very bytes
	// would succeed. The pointer is read again after the scan: a changed
	// generation (or a destroyed path) means the scan may hold another
	// lifetime's records, so this prune deletes nothing. A recreation after
	// this check replaces the records, so the scanned bytes no longer match
	// and every delete below is refused.
	//
	// THE FLOOR IS PUBLISHED BEFORE ANY RECORD IS RECLAIMED, on every
	// path. The deletes run newest first, so between two of them (or after
	// a failure on one) the pointer's chain can end at a record already
	// deleted, and committedVersions would then count a displaced
	// reservation below it as history. The pointer this prune read, with
	// every doomed version below its prune floor, is written before the
	// first delete: from then on those versions read as absent, whatever
	// the deletes have reached.
	claimFrom, claimRaw := cur, curRaw
	if expected == nil {
		after, afterRaw, err := b.loadCurrentRaw(ctx, path)
		if err != nil {
			return 0, err
		}
		if after.Version == 0 || after.Generation != cur.Generation || after.Version < cur.Version {
			return 0, nil
		}
		claimFrom, claimRaw = after, afterRaw
	}
	claimed := *claimFrom
	if oldestRetained > claimed.PruneFloor {
		claimed.PruneFloor = oldestRetained
	}
	if err := b.writeCurrent(ctx, path, &claimed, claimRaw); err != nil {
		if !errors.Is(err, ErrWriteConflict) {
			return 0, err
		}
		if expected != nil {
			return 0, staleReadError(*expected, cur.Version, false, false)
		}
		// Another writer moved the pointer since it was read: this prune
		// reclaims nothing, and the next one sees the new pointer.
		return 0, nil
	}
	pruned := 0
	for _, d := range doomed {
		// A refused delete means the record changed since the scan (a
		// concurrent destroy and recreate): it is not this prune's record,
		// so it is left alone.
		var deleted bool
		if d.version == earliest {
			deleted, err = b.tombstoneVersion(ctx, g, path, d)
		} else {
			deleted, err = g.CompareAndDelete(ctx, versionKey(path, d.version), d.raw)
		}
		if err != nil {
			if qberrors.IsNotFound(err) {
				continue
			}
			return pruned, &SecretsCauseError{Message: "prune version " + strconv.Itoa(d.version), Cause: err}
		}
		if deleted {
			pruned++
		}
	}
	return pruned, nil
}

// kvVersionRecord is one version record a scan read: its number, the exact
// bytes (for a compare-and-delete or swap) and whether it is a tombstone.
type kvVersionRecord struct {
	version   int
	raw       []byte
	entry     kvEntry
	destroyed bool
}

// committedVersions reports which of a path's scanned records are committed
// history under a pointer at curVersion. Not every record is: a writer that
// has reserved a version but not yet published its pointer holds a record
// that may still be unwound, and a writer that lost publication leaves one
// until it unwinds (or forever, if it crashed). The pointer's chain is
// walked from curVersion through each record's Prev (the version it
// replaced), following tombstones too, stopping at an absent record or at a
// Prev that is 0 or does not descend. A record on the chain is committed; a
// record inside a link's gap was displaced and is not; any other record at
// or below curVersion is committed.
func committedVersions(records []kvVersionRecord, curVersion int) map[int]bool {
	byVersion := make(map[int]kvVersionRecord, len(records))
	for _, r := range records {
		byVersion[r.version] = r
	}
	// The chain: the pointer's record and each record it replaced, as far
	// as the records reach. Each link (Prev, version) proves that no
	// version strictly between the two was the pointer's when the newer one
	// was reserved; a record in such a gap is a reservation that was
	// displaced, never published (its pointer swap expects a version the
	// pointer had already moved past).
	type link struct{ prev, version int }
	var chain []link
	onChain := make(map[int]bool)
	// lifetimeStart is the version of the lifetime's first record when the
	// chain reaches it: every record below it was reserved by a writer that
	// lost the first publication (or by an earlier lifetime's destroy in
	// flight), and none of it is this lifetime's history.
	lifetimeStart := 0
	for step := curVersion; ; {
		r, ok := byVersion[step]
		if !ok {
			break
		}
		onChain[step] = true
		prev := r.entry.Prev
		if r.entry.First && prev == 0 {
			lifetimeStart = step
			break
		}
		if prev == 0 || prev >= step {
			break
		}
		chain = append(chain, link{prev: prev, version: step})
		step = prev
	}
	committed := make(map[int]bool, len(records))
	for _, r := range records {
		if r.version > curVersion || r.version < lifetimeStart {
			continue
		}
		if onChain[r.version] {
			committed[r.version] = true
			continue
		}
		skipped := false
		for _, l := range chain {
			if l.prev < r.version && r.version < l.version {
				skipped = true
				break
			}
		}
		// A record below the chain's reach (a gap a prune, a destroy or
		// a record written before Prev existed left) has no evidence
		// against it and counts as committed, the old rule.
		if !skipped {
			committed[r.version] = true
		}
	}
	return committed
}

// versionVisible reports whether version is public history under the
// pointer cur: at or below the pointer, not claimed by a prune, and
// committed (a reservation that never became the pointer's version, or was
// displaced before it could, is not a version of the secret).
func (b *KVBackend) versionVisible(ctx context.Context, path string, cur *kvCurrentEntry, version int) (bool, error) {
	if version > cur.Version || version < cur.PruneFloor {
		return false, nil
	}
	if version == cur.Version {
		return true, nil
	}
	records, err := b.scanVersionRecords(ctx, path, cur.Version)
	if err != nil {
		return false, &SecretsCauseError{Message: "enumerate version history", Cause: err}
	}
	if err := b.pointerStill(ctx, path, cur); err != nil {
		return false, err
	}
	return committedVersions(records, cur.Version)[version], nil
}

// errHistoryMoved reports that the pointer a history read was judged against
// moved while the read scanned the records.
var errHistoryMoved = errors.New("secrets: the current pointer moved during a version history scan")

// pointerStill reports errHistoryMoved unless the pointer at path still
// holds cur's version, lifetime, deletion and prune floor. A prune publishes
// its floor before it reclaims any record, so a history scan made between
// two loads of an unchanged pointer saw every record the pointer's chain
// needs; a scan the pointer moved under may lack a record a concurrent prune
// reclaimed, the evidence that tells a stranded reservation from history.
func (b *KVBackend) pointerStill(ctx context.Context, path string, cur *kvCurrentEntry) error {
	now, err := b.loadCurrent(ctx, path)
	if err != nil {
		return err
	}
	if now.Version != cur.Version || now.Generation != cur.Generation || now.Deleted != cur.Deleted || now.PruneFloor != cur.PruneFloor {
		return errHistoryMoved
	}
	return nil
}

// scanVersionRecords enumerates the version records that exist for path,
// numbered 1..ceiling, oldest first. It reads only the surviving records:
// a history pruned to a handful of versions costs a handful of reads
// however many versions the path has had. A record above the ceiling is
// another writer's reservation in flight, not published history, and an
// unreadable record fails the scan: it is corruption, not an absence.
func (b *KVBackend) scanVersionRecords(ctx context.Context, path string, ceiling int) ([]kvVersionRecord, error) {
	prefix := kvBackendKeyPrefix + path + "/v/"
	var records []kvVersionRecord
	if err := b.store.Scan(ctx, prefix, func(key string, value []byte) error {
		rest := strings.TrimPrefix(key, prefix)
		// Only a bare number is this path's version: a deeper key belongs
		// to a child path such as path+"/v/3".
		if rest == "" || strings.ContainsFunc(rest, func(r rune) bool { return r < '0' || r > '9' }) {
			return nil
		}
		n, convErr := strconv.Atoi(rest)
		if convErr != nil || n < 1 || n > ceiling || value == nil {
			return nil
		}
		var entry kvEntry
		if err := json.Unmarshal(value, &entry); err != nil {
			// A damaged record is storage corruption, not a pruned
			// version: reading or rolling back past it, or deciding
			// which history is committed without it, would misreport it.
			return &SecretsCauseError{Message: "decode version record " + strconv.Itoa(n) + " of " + path, Cause: err}
		}
		records = append(records, kvVersionRecord{version: n, raw: bytes.Clone(value), entry: entry, destroyed: entry.Destroyed || entry.Pruned})
		return nil
	}); err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool { return records[i].version < records[j].version })
	return records, nil
}

// tombstoneVersion replaces the record r with a tombstone that keeps its
// timestamps and author and drops its payload, only while the record still
// holds the bytes the scan read.
func (b *KVBackend) tombstoneVersion(ctx context.Context, g guardedKVStore, path string, r kvVersionRecord) (bool, error) {
	now := time.Now().UTC()
	tomb := r.entry
	tomb.Data = nil
	tomb.Metadata = nil
	tomb.Pruned = true
	tomb.DeletedAt = &now
	next, err := json.Marshal(tomb)
	if err != nil {
		return false, err
	}
	return g.CompareAndSwap(ctx, versionKey(path, r.version), r.raw, next)
}

// allocateAndReserve allocates the next version number and reserves its key,
// retrying past concurrent winners on a guarded store (review 994): each
// refused reservation means another process took the number after our scan,
// so the scan runs again — the winner's surviving key pushes the next
// allocation past it. Bounded; exhaustion fails closed with ErrWriteConflict
// rather than guessing.
func (b *KVBackend) allocateAndReserve(ctx context.Context, path string, pointerCount int, build func(version int) *kvEntry) (int, error) {
	for attempt := 0; attempt < versionReserveAttempts; attempt++ {
		nextVer, err := b.nextVersionNumber(ctx, path, pointerCount)
		if err != nil {
			return 0, err
		}
		taken, err := b.reserveEntry(ctx, path, nextVer, build(nextVer))
		if err != nil {
			return 0, err
		}
		if !taken {
			return nextVer, nil
		}
	}
	return 0, &SecretsSentinelCauseError{Sentinel: ErrWriteConflict,
		Cause: errors.New("version allocation lost every reservation race")}
}

// versionReserveAttempts bounds allocateAndReserve: each retry means a
// concurrent writer won a number after our scan, and more than a few in one
// call is pathological contention better answered with the conflict error.
const versionReserveAttempts = 4

// Get retrieves the current version of a secret.
func (b *KVBackend) Get(ctx context.Context, path string) (map[string][]byte, map[string]string, error) {
	if path == "" {
		return nil, nil, ErrInvalidPath
	}
	// A current read is two store reads, the pointer and then its version.
	// A concurrent write on any node can publish a newer version and prune
	// the one the pointer named in between, so a missing version under a
	// pointer that has since moved is retried against the new pointer; the
	// secret existed throughout. A missing version under an unmoved pointer
	// is reported as it is. GetVersion keeps its exact-version semantics.
	for attempt := 1; ; attempt++ {
		cur, err := b.loadCurrent(ctx, path)
		if err != nil {
			return nil, nil, err
		}
		if cur.Version == 0 {
			return nil, nil, ErrSecretNotFound
		}
		if cur.Deleted {
			return nil, nil, ErrSecretDeleted
		}
		data, metadata, err := b.getVersion(ctx, path, cur.Version)
		if !errors.Is(err, ErrVersionNotFound) || attempt >= currentReadAttempts {
			return data, metadata, err
		}
		now, reloadErr := b.loadCurrent(ctx, path)
		if reloadErr != nil {
			// The version is missing and the pointer cannot be read again,
			// so whether a writer moved it is unknown: report the store
			// failure, not an absence the caller would act on.
			return nil, nil, &SecretsCauseError{Message: "reload current pointer after a missing version", Cause: reloadErr}
		}
		if now.Version == cur.Version && now.Generation == cur.Generation {
			return data, metadata, err
		}
	}
}

// currentReadAttempts bounds how often Get follows a pointer that moved while
// a concurrent prune removed the version it named.
const currentReadAttempts = 4

// GetVersion retrieves a specific version of a secret.
func (b *KVBackend) GetVersion(ctx context.Context, path string, version int) (map[string][]byte, map[string]string, error) {
	if path == "" {
		return nil, nil, ErrInvalidPath
	}
	if version <= 0 {
		return nil, nil, ErrVersionMustBePositive
	}
	// Only committed history is readable by number: a reservation above or
	// beside the pointer's chain, or a version a guarded prune claimed, is
	// absent even while its record remains.
	// A pointer that moves while the history is scanned is loaded again.
	for attempt := 0; attempt < currentReadAttempts; attempt++ {
		cur, err := b.loadCurrent(ctx, path)
		if err != nil {
			return nil, nil, err
		}
		// With no pointer nothing is published: a first writer persists
		// its record before it publishes the pointer, and a writer that
		// dies in between leaves a record that never commits.
		if cur.Version == 0 {
			return nil, nil, ErrVersionNotFound
		}
		visible, err := b.versionVisible(ctx, path, cur, version)
		if errors.Is(err, errHistoryMoved) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !visible {
			return nil, nil, ErrVersionNotFound
		}
		return b.getVersion(ctx, path, version)
	}
	return nil, nil, &SecretsSentinelCauseError{Sentinel: ErrWriteConflict, Cause: errHistoryMoved}
}

// List returns all secret paths matching the prefix.
func (b *KVBackend) List(ctx context.Context, prefix string) ([]string, error) {
	fullPrefix := kvBackendKeyPrefix + prefix
	var paths []string
	seen := make(map[string]struct{})
	err := b.store.Scan(ctx, fullPrefix, func(key string, _ []byte) error {
		// Keys are: _qb/secrets/<path>/current or _qb/secrets/<path>/v/<N>
		rel := strings.TrimPrefix(key, kvBackendKeyPrefix)
		// Extract the path (everything before the last slash component that is
		// either "current" or starts with "v/").
		parts := strings.Split(rel, "/")
		if len(parts) < 2 {
			return nil
		}
		var secretPath string
		switch {
		case parts[len(parts)-1] == "current":
			secretPath = strings.Join(parts[:len(parts)-1], "/")
		case len(parts) >= 3 && parts[len(parts)-2] == "v":
			secretPath = strings.Join(parts[:len(parts)-2], "/")
		default:
			return nil
		}
		if _, ok := seen[secretPath]; !ok {
			seen[secretPath] = struct{}{}
			paths = append(paths, secretPath)
		}
		return nil
	})
	return paths, err
}

// Delete soft-deletes a secret (preserves versions).
func (b *KVBackend) Delete(ctx context.Context, path string) error {
	if path == "" {
		return ErrInvalidPath
	}
	lock := b.lockPath(path)
	lock.Lock()
	defer lock.Unlock()

	cur, observedRaw, err := b.loadCurrentRaw(ctx, path)
	if err != nil {
		return err
	}
	if cur.Version == 0 {
		return ErrSecretNotFound
	}
	now := time.Now()
	cur.Deleted = true
	cur.DeletedAt = &now
	return b.writeCurrent(ctx, path, cur, observedRaw)
}

// Destroy permanently removes all versions of a secret.
//
// THE CURRENT POINTER GOES FIRST, and the order is the contract: the deletes
// below are individual KV operations, so a crash mid-destroy is always
// possible. Deleting the pointer first makes ABSENCE truthful from the very
// first delete — a reader racing a partial destroy sees a missing secret,
// never a pointer to a version that no longer exists (which presented as an
// unreadable, unrecoverable path to the one caller that destroys credentials,
// go-quicbaas#102 review 944). Everything after the pointer is idempotent
// GARBAGE COLLECTION: surviving version entries are enumerated by SCAN rather
// than by the pointer's count — after a crash the pointer is gone and its
// count with it — so a re-entered Destroy finds and finishes the leftovers
// instead of failing on the absent pointer, and tolerates entries a previous
// attempt already removed. Only a path with neither pointer nor version
// entries is NotFound.
//
// THE SWEEP IS BOUNDED TO THE PRE-ENUMERATED SET — the scan runs before the
// pointer delete, and only those keys are deleted. That bound is what a
// concurrent writer's survival rests on when locks cannot see it (another
// process on the shared store): a Store that read the pointer just before
// the delete lands its next-numbered version and pointer untouched, and the
// path reads back coherently as that writer's data. The residual is stated
// honestly: a cross-process writer's POINTER landing inside the delete's own
// window is lost (absence, never corruption) — the version-number half of
// the old residual is closed by keyspace-derived allocation
// (nextVersionNumber), which keeps any concurrent write's numbers disjoint
// from the enumerated set. The pointer ordering needs a storage-level
// conditional write to close — go-quicbaas#120,
// which tracks cross-node arbitration for every write path of this backend
// — and are out of scope for a lock this process holds.
func (b *KVBackend) Destroy(ctx context.Context, path string) error {
	if path == "" {
		return ErrInvalidPath
	}
	lock := b.lockPath(path)
	lock.Lock()
	defer lock.Unlock()

	cur, observedRaw, err := b.loadCurrentRaw(ctx, path)
	if err != nil {
		return err
	}

	// Surviving version entries, by scan. The prefix is shared with any
	// SIBLING secret whose own path begins "<path>/v/", so only keys whose
	// remainder is a bare version number are this secret's — deleting on the
	// raw prefix would destroy that sibling's records.
	versionPrefix := kvBackendKeyPrefix + path + "/v/"
	var versionKeys []string
	if scanErr := b.store.Scan(ctx, versionPrefix, func(key string, _ []byte) error {
		rest := strings.TrimPrefix(key, versionPrefix)
		if rest == "" || strings.ContainsFunc(rest, func(r rune) bool { return r < '0' || r > '9' }) {
			return nil
		}
		versionKeys = append(versionKeys, key)
		return nil
	}); scanErr != nil {
		return &SecretsCauseError{Message: "destroy: enumerate versions", Cause: scanErr}
	}

	if cur.Version == 0 && len(versionKeys) == 0 {
		return ErrSecretNotFound
	}

	if cur.Version != 0 {
		// THE POINTER DELETE IS CONDITIONAL ON THE OBSERVED GENERATION where
		// the store can arbitrate it (go-quicbaas#120, owner-ruled
		// 2026-08-24): CompareAndDelete presents the exact raw bytes this
		// destroy READ, so a pointer a concurrent Store re-published — in
		// another process, beneath every stripe — refuses the delete and the
		// acknowledged write SURVIVES. The refusal fails this destroy closed
		// (ErrWriteConflict): nothing was deleted, the next attempt
		// re-observes the world. On a store without the capability the
		// unconditional delete remains, with the residual stated on the
		// type's concurrency contract.
		if g, ok := b.store.(guardedKVStore); ok && len(observedRaw) > 0 {
			deleted, delErr := g.CompareAndDelete(ctx, currentKey(path), observedRaw)
			if delErr != nil {
				return &SecretsCauseError{Message: "destroy: failed to delete current pointer", Cause: delErr}
			}
			if !deleted {
				return &SecretsSentinelCauseError{Sentinel: ErrWriteConflict,
					Cause: errors.New("a concurrent writer re-published the pointer; the destroy was refused")}
			}
		} else if delErr := b.store.Delete(ctx, currentKey(path)); delErr != nil && !qberrors.IsNotFound(delErr) {
			return &SecretsCauseError{Message: "destroy: failed to delete current pointer", Cause: delErr}
		}
	}
	for _, key := range versionKeys {
		if delErr := b.store.Delete(ctx, key); delErr != nil && !qberrors.IsNotFound(delErr) {
			return &SecretsCauseError{Message: "destroy: failed to delete version", Cause: delErr}
		}
	}
	return nil
}

// ListVersions returns metadata for all versions of a secret.
func (b *KVBackend) ListVersions(ctx context.Context, path string) ([]*VersionMetadata, error) {
	if path == "" {
		return nil, ErrInvalidPath
	}
	// The surviving records are enumerated, not every number up to the
	// pointer: retention deletes retired versions, and probing each one
	// would make every read cost the path's lifetime write count. Pruned
	// and destroyed versions leave gaps; absence is ordinary here. An
	// OUTAGE is not a gap: a failed scan is returned, never a truncated
	// history presented as complete (the #109 class, at this seam). The
	// scan is judged against a pointer that held across it, loaded again
	// when it moved.
	var cur *kvCurrentEntry
	var records []kvVersionRecord
	for attempt := 0; ; attempt++ {
		if attempt == currentReadAttempts {
			return nil, &SecretsSentinelCauseError{Sentinel: ErrWriteConflict, Cause: errHistoryMoved}
		}
		var err error
		cur, err = b.loadCurrent(ctx, path)
		if err != nil {
			return nil, err
		}
		if cur.Version == 0 {
			return nil, ErrSecretNotFound
		}
		records, err = b.scanVersionRecords(ctx, path, cur.Version)
		if err != nil {
			return nil, &SecretsCauseError{Message: "list version entry", Cause: err}
		}
		err = b.pointerStill(ctx, path, cur)
		if errors.Is(err, errHistoryMoved) {
			continue
		}
		if err != nil {
			return nil, err
		}
		break
	}
	// The listing is the committed history: a reservation that has not
	// become (or never will become) the pointer's version is no version of
	// the secret, and a version a guarded prune claimed is gone, except the
	// earliest record, which the prune keeps as the creation tombstone.
	committed := committedVersions(records, cur.Version)
	var versions []*VersionMetadata
	creation := true
	for _, r := range records {
		if !committed[r.version] {
			continue
		}
		earliest := creation
		creation = false
		claimed := r.version < cur.PruneFloor
		if claimed && !earliest {
			continue
		}
		entry := r.entry
		if claimed {
			entry.Pruned = true
		}
		vm := &VersionMetadata{
			Version:   entry.Version,
			CreatedAt: entry.CreatedAt,
			CreatedBy: entry.CreatedBy,
			Deleted:   entry.Destroyed || entry.Pruned,
			Pruned:    entry.Pruned,
		}
		if entry.DeletedAt != nil {
			vm.DeletedAt = entry.DeletedAt
		}
		versions = append(versions, vm)
	}
	return versions, nil
}

// RollbackVersion returns the version it stored. It restores a previous version as the current version.
func (b *KVBackend) RollbackVersion(ctx context.Context, path string, version int) (int, error) {
	if path == "" {
		return 0, ErrInvalidPath
	}
	if version <= 0 {
		return 0, ErrVersionMustBePositive
	}
	lock := b.lockPath(path)
	lock.Lock()
	defer lock.Unlock()

	cur, observedRaw, err := b.loadCurrentRaw(ctx, path)
	if err != nil {
		return 0, err
	}
	if cur.Version == 0 {
		return 0, ErrSecretNotFound
	}
	if version > cur.Version {
		return 0, ErrVersionNotFound
	}
	if visible, err := b.versionVisible(ctx, path, cur, version); errors.Is(err, errHistoryMoved) {
		// The rollback publishes conditionally on the pointer it read,
		// which has moved: it would lose that swap.
		return 0, &SecretsSentinelCauseError{Sentinel: ErrWriteConflict, Cause: err}
	} else if err != nil {
		return 0, err
	} else if !visible {
		return 0, ErrVersionNotFound
	}

	// Load the target version to get its data. Only ABSENCE is
	// ErrVersionNotFound; an outage must not make the rollback target seem
	// nonexistent — for rotation that read as "nothing to restore" exactly
	// when restoring mattered most.
	raw, err := b.store.Get(ctx, versionKey(path, version))
	if err != nil {
		if qberrors.IsNotFound(err) {
			return 0, ErrVersionNotFound
		}
		return 0, &SecretsCauseError{Message: "load rollback target", Cause: err}
	}
	if raw == nil {
		return 0, ErrVersionNotFound
	}
	var oldEntry kvEntry
	if err := json.Unmarshal(raw, &oldEntry); err != nil {
		return 0, &SecretsSentinelCauseError{Sentinel: ErrDeserializationFailed, Cause: err}
	}
	if oldEntry.Pruned {
		return 0, ErrVersionNotFound // retention removed it; its tombstone holds no payload
	}
	if oldEntry.Destroyed {
		return 0, ErrVersionDestroyed
	}

	// Write as a new version, allocated by the same never-reuse rule Store
	// follows (see nextVersionNumber), reserved against concurrent winners
	// exactly as Store reserves (review 994).
	now := time.Now()
	createdBy := auth.PrincipalFromContext(ctx)
	prev := cur.Version
	nextVer, err := b.allocateAndReserve(ctx, path, cur.Version, func(version int) *kvEntry {
		return &kvEntry{
			Path:      path,
			Data:      oldEntry.Data,
			Metadata:  oldEntry.Metadata,
			Version:   version,
			CreatedAt: now,
			UpdatedAt: now,
			CreatedBy: createdBy,
			Prev:      prev,
		}
	})
	if err != nil {
		return 0, err
	}
	cur.Version = nextVer
	cur.Deleted = false
	cur.DeletedAt = nil
	// Rollback demands an existing history, so the pointer write is always
	// an UPDATE, conditional on the pointer this rollback read. The same
	// unreserve-on-failure applies (review 995).
	if err := b.writeCurrent(ctx, path, cur, observedRaw); err != nil {
		if delErr := b.store.Delete(ctx, versionKey(path, nextVer)); delErr != nil && !qberrors.IsNotFound(delErr) {
			return 0, errors.Join(err, &SecretsCauseError{
				Message: "unreserve version " + strconv.Itoa(nextVer) + " after failed publication", Cause: delErr})
		}
		return 0, err
	}
	return nextVer, nil
}

// Rollback restores a previous version as RollbackVersion does.
func (b *KVBackend) Rollback(ctx context.Context, path string, version int) error {
	_, err := b.RollbackVersion(ctx, path, version)
	return err
}

// Type returns the backend type identifier.
func (b *KVBackend) Type() string { return kvBackendType }

// CurrentLifetime returns the generation of path's current pointer
// (LifetimeReader): drawn when the pointer is first published, renewed only
// by a write after Destroy. A path with no pointer reports "".
func (b *KVBackend) CurrentLifetime(ctx context.Context, path string) (string, error) {
	if path == "" {
		return "", ErrInvalidPath
	}
	cur, err := b.loadCurrent(ctx, path)
	if err != nil {
		return "", err
	}
	return cur.Generation, nil
}

// Close is a no-op; the underlying KV store's lifecycle is owned by the caller.
func (b *KVBackend) Close() error { return nil }

// ---------------------------------------------------------------------------
// internal helpers
// ---------------------------------------------------------------------------

func currentKey(path string) string {
	return kvBackendKeyPrefix + path + "/current"
}

func versionKey(path string, version int) string {
	return fmt.Sprintf("%s%s/v/%d", kvBackendKeyPrefix, path, version)
}

func (b *KVBackend) loadCurrent(ctx context.Context, path string) (*kvCurrentEntry, error) {
	cur, _, err := b.loadCurrentRaw(ctx, path)
	return cur, err
}

// loadCurrentRaw additionally returns the pointer's RAW stored bytes — the
// exact value a guarded CompareAndDelete must present to delete only the
// generation it observed. raw is nil when the pointer is absent.
func (b *KVBackend) loadCurrentRaw(ctx context.Context, path string) (*kvCurrentEntry, []byte, error) {
	raw, err := b.store.Get(ctx, currentKey(path))
	if err != nil {
		// A missing current pointer is an ordinary fresh path. The canonical
		// stores (pkg/kvstore, the daemon's sdkKVStore) report it as a
		// not-found ERROR, not (nil, nil); treating that error as fatal meant
		// the persistent secrets backend could not store its FIRST version.
		if qberrors.IsNotFound(err) {
			return &kvCurrentEntry{}, nil, nil
		}
		return nil, nil, &SecretsCauseError{Message: "load current pointer", Cause: err}
	}
	if raw == nil {
		return &kvCurrentEntry{}, nil, nil
	}
	var cur kvCurrentEntry
	if err := json.Unmarshal(raw, &cur); err != nil {
		return nil, nil, &SecretsSentinelCauseError{Sentinel: ErrDeserializationFailed, Cause: err}
	}
	return &cur, raw, nil
}

// writeCurrent publishes the pointer, conditional on observedRaw — the exact
// pointer bytes the caller's read saw before mutating (go-quicbaas#120). On a
// guarded store a nil observedRaw (the path was ABSENT) rides PutIfAbsent and
// a non-nil one rides CompareAndSwap, so two cross-process writers racing
// one pointer cannot both be acknowledged: the loser fails closed with
// ErrWriteConflict and re-derives on retry. On an unguarded store the write
// is an unconditional put, the single-writer deployment the type states.
func (b *KVBackend) writeCurrent(ctx context.Context, path string, cur *kvCurrentEntry, observedRaw []byte) error {
	raw, err := json.Marshal(cur)
	if err != nil {
		return &SecretsSentinelCauseError{Sentinel: ErrSerializationFailed, Cause: err}
	}
	g, guarded := b.store.(guardedKVStore)
	if !guarded {
		if err := b.store.Put(ctx, currentKey(path), raw); err != nil {
			return &SecretsCauseError{Message: "write current pointer", Cause: err}
		}
		return nil
	}
	var stored bool
	if observedRaw == nil {
		stored, err = g.PutIfAbsent(ctx, currentKey(path), raw)
	} else {
		stored, err = g.CompareAndSwap(ctx, currentKey(path), observedRaw, raw)
	}
	if err != nil {
		return &SecretsCauseError{Message: "write current pointer", Cause: err}
	}
	if !stored {
		return &SecretsSentinelCauseError{Sentinel: ErrWriteConflict,
			Cause: &PointerConflictError{FirstPublish: observedRaw == nil}}
	}
	return nil
}

// reserveEntry writes a version entry. On a guarded store the key is
// RESERVED via PutIfAbsent (review 994): version numbers derive from a scan,
// so two processes can both allocate N+1 — an unconditional Put would let
// the second overwrite the first's acknowledged bytes while the pointer
// arbitration elects the loser's data. A refused reservation reports
// taken=true and the caller re-allocates past the winner; on an unguarded
// store the unconditional write remains, under the type's stated fallback
// contract (one writer process).
func (b *KVBackend) reserveEntry(ctx context.Context, path string, version int, entry *kvEntry) (taken bool, err error) {
	raw, err := json.Marshal(entry)
	if err != nil {
		return false, &SecretsSentinelCauseError{Sentinel: ErrSerializationFailed, Cause: err}
	}
	if g, ok := b.store.(guardedKVStore); ok {
		stored, err := g.PutIfAbsent(ctx, versionKey(path, version), raw)
		if err != nil {
			return false, &SecretsCauseError{Message: "reserve version entry", Cause: err}
		}
		return !stored, nil
	}
	if err := b.store.Put(ctx, versionKey(path, version), raw); err != nil {
		return false, &SecretsCauseError{Message: "write version entry", Cause: err}
	}
	return false, nil
}

func (b *KVBackend) getVersion(ctx context.Context, path string, version int) (map[string][]byte, map[string]string, error) {
	raw, err := b.store.Get(ctx, versionKey(path, version))
	if err != nil {
		// The inverse misclassification: an absent version reported as a
		// backend failure. Absence is ErrVersionNotFound whichever way the
		// store spells it.
		if qberrors.IsNotFound(err) {
			return nil, nil, ErrVersionNotFound
		}
		return nil, nil, &SecretsCauseError{Message: "get version entry", Cause: err}
	}
	if raw == nil {
		return nil, nil, ErrVersionNotFound
	}
	var entry kvEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, nil, &SecretsSentinelCauseError{Sentinel: ErrDeserializationFailed, Cause: err}
	}
	if entry.Pruned {
		// Retention removed this version: absent, as on the other backends.
		return nil, nil, ErrVersionNotFound
	}
	if entry.Destroyed {
		return nil, nil, ErrVersionDestroyed
	}
	// Report the version read, as the memory and encrypted backends do, on a
	// copy: the version names this read, not the stored record
	// (go-quicbaas#179).
	metadata := make(map[string]string, len(entry.Metadata)+1)
	for k, v := range entry.Metadata {
		metadata[k] = v
	}
	metadata["version"] = strconv.Itoa(version)
	return entry.Data, metadata, nil
}
