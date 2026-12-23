// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package orchestration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// =============================================================================
// ProjectStore — Interface
// =============================================================================

// ProjectStore defines the persistence contract for Project entities.
type ProjectStore interface {
	// Create persists a new project. Returns ProjectAlreadyExistsError if
	// a project with the same TenantID+Name already exists.
	Create(ctx context.Context, project *Project) error

	// Get retrieves a project by its ID within the given tenant.
	Get(ctx context.Context, tenantID, projectID string) (*Project, error)

	// GetByName retrieves a project by its name within the given tenant.
	GetByName(ctx context.Context, tenantID, name string) (*Project, error)

	// Update replaces the stored project. Returns ProjectNotFoundError if not found.
	Update(ctx context.Context, project *Project) error

	// Delete removes a project by ID. Returns ProjectNotFoundError if not found.
	Delete(ctx context.Context, tenantID, projectID string) error

	// ListByTenant returns all projects owned by the given tenant.
	ListByTenant(ctx context.Context, tenantID string) ([]*Project, error)
}

// ProjectDeleteSettler settles a Delete that returned an error. The
// delete is guarded on the bytes it read, so moving the record to
// different bytes means a delete still pending can never apply.
type ProjectDeleteSettler interface {
	// SettleDelete reports gone true when the record is absent. Otherwise
	// it re-stamps the record with a guarded swap and reports gone false:
	// from then on the pending delete cannot apply.
	SettleDelete(ctx context.Context, tenantID, projectID string) (gone bool, err error)
}

var _ ProjectDeleteSettler = (*projectStore)(nil)

// ProjectVersionedDeleter deletes a project only while its stored record
// still carries the UpdatedAt the caller read (readAt). A record re-stamped
// or updated since (by SettleDelete, say) is refused with *ProjectStoreError
// and nothing is removed.
type ProjectVersionedDeleter interface {
	DeleteIfUnchanged(ctx context.Context, tenantID, projectID string, readAt time.Time) error
}

// ProjectDeletingMarker is implemented by a store that can move a project
// into the deleting state before its workspace is torn down. MarkDeleting
// refuses with *ProjectStoreError when the record no longer carries the
// version the caller read (readAt), so a delete never tears down a project
// changed since it read it; a record already deleting is accepted, so a
// retried delete proceeds. It returns the version the record now carries,
// on which the record delete is then guarded.
type ProjectDeletingMarker interface {
	MarkDeleting(ctx context.Context, tenantID, projectID string, readAt time.Time) (time.Time, error)
}

// ProjectDeleteFenceTTL is how long a project's delete fence holds after it
// was last placed or renewed. A live delete renews its fence well inside it;
// a fence a crashed delete left behind stops holding after it, so a project
// that survived the crash can be bound or deleted again. A tombstone never
// goes stale.
const ProjectDeleteFenceTTL = 10 * time.Minute

// ProjectDeletingError refuses an update of a project a delete has marked
// deleting: its workspace is being torn down, so the change could never
// apply to a live project. The caller finds the project gone once the
// delete finishes, or retries a delete that stopped.
type ProjectDeletingError struct {
	TenantID  string
	ProjectID string
}

// Error implements the error interface.
func (e *ProjectDeletingError) Error() string {
	return ErrProjectStore.Error() + ": project " + e.ProjectID + " is being deleted; it cannot be updated"
}

// Unwrap returns the store sentinel for errors.Is support.
func (e *ProjectDeletingError) Unwrap() error { return ErrProjectStore }

var _ ProjectVersionedDeleter = (*projectStore)(nil)

// =============================================================================
// Key-segment errors
// =============================================================================

// ProjectKeySegmentError reports an identifier the project store cannot use as
// a key segment.
//
// It bridges two contracts that must both hold. Callers of the store match the
// store's validation vocabulary (ErrProjectInvalid / *ProjectInvalidError,
// which pkg/service maps onto a client error), while the key layout in
// store_keys.go states the isolation rule that was broken
// (ErrInvalidKeySegment / *KeySegmentError). Unwrap returns both, so errors.Is
// and errors.As succeed against either contract without the store having to
// duplicate the validation itself.
type ProjectKeySegmentError struct {
	// Invalid restates the violation in the project store's vocabulary.
	Invalid *ProjectInvalidError

	// Segment is the underlying *KeySegmentError from the key layout.
	Segment error
}

// Error implements the error interface.
func (e *ProjectKeySegmentError) Error() string { return e.Invalid.Error() }

// Unwrap exposes both wrapped contracts to errors.Is and errors.As.
func (e *ProjectKeySegmentError) Unwrap() []error { return []error{e.Invalid, e.Segment} }

// projectKeyError converts a key-layout violation into the store's dual-contract
// error. Any other error passes through untouched.
func projectKeyError(err error) error {
	var segment *KeySegmentError
	if !errors.As(err, &segment) {
		return err
	}
	return &ProjectKeySegmentError{
		Invalid: &ProjectInvalidError{Field: segment.Field, Message: segment.Message},
		Segment: err,
	}
}

// =============================================================================
// Key derivation
// =============================================================================

// projectRecordKey returns the key holding one project record:
// orch/project/{tenantID}/{projectID}.
func projectRecordKey(tenantID, projectID string) (string, error) {
	key, err := entityKey(projectKeyspace, tenantID, "id", projectID)
	if err != nil {
		return "", projectKeyError(err)
	}
	return key, nil
}

// projectNameIndexKey returns the key holding one name-index entry:
// orch/projectname/{tenantID}/{name} -> projectID.
//
// The project name is itself a key segment, so it is validated exactly like an
// identifier: a name that is empty or contains the separator is rejected rather
// than encoded. Names are user-visible labels chosen from the same character
// set as identifiers, so an escaping scheme would buy nothing but ambiguity.
func projectNameIndexKey(tenantID, name string) (string, error) {
	key, err := entityKey(projectNameKeyspace, tenantID, "name", name)
	if err != nil {
		return "", projectKeyError(err)
	}
	return key, nil
}

// projectNameScope returns the tenant's name-index prefix. It doubles as the
// lock name that serializes name reservations within a tenant.
func projectNameScope(tenantID string) (string, error) {
	prefix, err := tenantPrefix(projectNameKeyspace, tenantID)
	if err != nil {
		return "", projectKeyError(err)
	}
	return prefix, nil
}

// =============================================================================
// projectStore — the single KV-backed ProjectStore
// =============================================================================

// projectStore is the only ProjectStore implementation. It holds no copy of the
// data it serves: every method reads from, and writes to, the injected
// interfaces.KVStore. Durability, replication and encryption-at-rest are
// therefore properties of the injected store alone — an in-memory KV makes this
// a fast test double, and the server's qrdb-backed KV makes the very same code
// durable and replicated.
type projectStore struct {
	kv      interfaces.KVStore
	auditor StoreAuditor

	// creator and deleter are kv's guarded-write capabilities, asserted once at
	// construction. Nil when the backing store cannot decide a contested write,
	// in which case CreateProject refuses rather than probing and hoping.
	//
	// Both halves are needed. A name reservation is claimed with a guarded
	// create and released with a guarded delete, and an unguarded release can
	// remove a reservation another node legitimately took (go-qrdb#41).
	creator guardedCreator
	deleter guardedDeleter

	// swapper is kv's guarded swap, asserted once like the others. A failed
	// record delete is settled with it (SettleDelete); nil means a failed
	// delete cannot be settled here.
	swapper guardedSwapper

	// transactor is kv's guarded multi-key commit, asserted once like the
	// others. A rename commits its record and its name with it, fenced on
	// its name hold; nil means a rename is refused.
	transactor guardedTransactor

	// recordMu serializes the read-modify-write sequence on one project
	// record. Writes to different projects proceed in parallel.
	recordMu keyedMutex

	// nameMu serializes name-index reservations within one tenant, which is
	// the one resource two different projects contend for. It is always
	// acquired after recordMu and never held while acquiring recordMu, so the
	// two locks cannot deadlock.
	nameMu keyedMutex

	// now is the store's clock; tests advance it to expire a rename hold.
	now func() time.Time
}

// Compile-time interface satisfaction check.
var _ ProjectStore = (*projectStore)(nil)

// NewProjectStore returns a ProjectStore backed by kv.
//
// The backing store decides the storage semantics: pass kvstore.NewMemory() for
// an in-process store, or the server's qrdb-backed KV for a durable, replicated
// one. There is no second implementation to keep in sync.
func NewProjectStore(kv interfaces.KVStore, opts ...StoreOption) ProjectStore {
	cfg := newStoreConfig(opts...)
	store := &projectStore{kv: kv, auditor: cfg.auditor, now: time.Now}
	// Asserted once: the capabilities are static properties of the injected
	// store, so probing them per call would ask the same question forever.
	if creator, ok := kv.(guardedCreator); ok {
		store.creator = creator
	}
	if deleter, ok := kv.(guardedDeleter); ok {
		store.deleter = deleter
	}
	if swapper, ok := kv.(guardedSwapper); ok {
		store.swapper = swapper
	}
	if transactor, ok := kv.(guardedTransactor); ok {
		store.transactor = transactor
	}
	return store
}

// NewInMemoryProjectStore returns a memory-backed binding of the store returned
// by NewProjectStore — not a second implementation. It is equivalent to
// NewProjectStore(kvstore.NewMemory()) and exists for tests and embedded use
// that need no durability.
func NewInMemoryProjectStore() ProjectStore {
	// go-qrdb's memory KVStore rather than kvstore.NewMemory(): a name
	// reservation is a guarded create, and that adapter wraps a raw storage
	// engine with no conditional write to delegate to.
	return NewProjectStore(NewMemoryTaskKV())
}

// projectTenantContext stamps tenantID onto ctx when it names no tenant.
//
// THE SIXTH INSTANCE OF THE SAME DEFECT, and taskTenantContext's own comment
// predicted it: "doing it in the store rather than at each caller is what stops
// there being a sixth: a reader that forgets to stamp is invisible until it
// destroys something." Projects were counted as fixed in #634 — but that fix
// landed in pkg/service (projectStoreContext), so every caller that reaches the
// store WITHOUT going through the service was still unguarded.
//
// The caller that did: job recovery at daemon start. recoverOrchestrationJobs
// builds its context from context.Background(), resumeJob passes it straight
// down, and launchJob reads the project through loadJobProject THIRTY-FIVE LINES
// before it stamps the tenant on anything. The tenant-routed KV resolved the
// shared store, the project was not there, loadJobProject swallowed the
// not-found at Debug and returned nil, and the resumed SDLC job died on
// requireProject:
//
//	job <id> completed with error: sdlc: invalid project: the job carries no
//	project record; the worker's checkout is described from it
//
// Two jobs on the burn-in node, both resumed after a restart, both charged
// against their task's attempt budget for a fault that was entirely ours.
//
// A context that already names a tenant is left exactly as it is: which tenant a
// caller may act as is an admission decision made above this layer, and this
// helper must never redirect a read or a write into a tenant the caller was not
// admitted to.
func projectTenantContext(ctx context.Context, tenantID string) context.Context {
	if tenantID == "" || TenantFromContext(ctx) != "" {
		return ctx
	}
	return ContextWithTenant(ctx, tenantID)
}

// ready reports whether the store was constructed with a backing KV.
func (s *projectStore) ready() error {
	if s.kv == nil {
		return &ProjectStoreError{Message: "kv store must not be nil"}
	}
	return nil
}

// =============================================================================
// Create
// =============================================================================

// Create persists a new project and reserves its name within the tenant.
func (s *projectStore) Create(ctx context.Context, project *Project) error {
	var tenantID, projectID string
	if project != nil {
		tenantID, projectID = project.TenantID, project.ID
	}
	err := s.create(ctx, project)
	s.audit(ctx, AuditActionCreate, tenantID, projectID, err)
	return err
}

func (s *projectStore) create(ctx context.Context, project *Project) error {
	if project != nil {
		ctx = projectTenantContext(ctx, project.TenantID)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.ready(); err != nil {
		return err
	}
	if project == nil {
		return &ProjectInvalidError{Message: "project must not be nil"}
	}

	// A create is a class write: the writer the code path set becomes the
	// project's manager, and a write with no class is refused. Whatever
	// record the caller put on the project is replaced, never stored.
	if err := checkProjectWriter(ctx, writerclass.Record{}, writerclass.OpCreate, project.Name); err != nil {
		return err
	}
	project.Writer, _ = writerclass.WriterFrom(ctx)

	recordKey, err := projectRecordKey(project.TenantID, project.ID)
	if err != nil {
		return err
	}
	nameKey, err := projectNameIndexKey(project.TenantID, project.Name)
	if err != nil {
		return err
	}
	nameScope, err := projectNameScope(project.TenantID)
	if err != nil {
		return err
	}

	if err := s.guarded(); err != nil {
		return err
	}

	unlockRecord := s.recordMu.lock(recordKey)
	defer unlockRecord()
	unlockName := s.nameMu.lock(nameScope)
	defer unlockName()

	now := time.Now().UTC()
	if project.CreatedAt.IsZero() {
		project.CreatedAt = now
	}
	project.UpdatedAt = now

	// Marshal before touching the KV so an unencodable project cannot leave
	// half a create behind.
	data, marshalErr := marshalProject(project)
	if marshalErr != nil {
		return marshalErr
	}

	// STEP 1 — THE RECORD FIRST, guarded: two projects must not share an ID.
	//
	// The order of these two writes is the whole correctness argument, so it is
	// stated here rather than left to be re-derived:
	//
	//	A NAME RESERVATION IS PUBLISHED ONLY AFTER ITS PROJECT'S RECORD EXISTS.
	//
	// Every writer upholds it — create by this ordering, rename because the
	// record it re-points already exists — and reserveName depends on it to
	// tell an abandoned reservation from a live one. See reserveName.
	stored, err := s.creator.PutIfAbsent(ctx, recordKey, data)
	if err != nil {
		return &ProjectStoreError{Message: "failed to write project: " + err.Error()}
	}
	if !stored {
		// The ID collided, not the name. Nothing to undo: the record under that
		// key belongs to the project that got there first, and this create
		// never reached the name. Reported with the same typed error the
		// earlier shapes used, so callers matching on it are unaffected.
		return &ProjectAlreadyExistsError{TenantID: project.TenantID, Name: project.Name}
	}

	// STEP 2 — the name is the uniqueness decision, and the store makes it.
	reserved, _, err := s.reserveName(ctx, nameKey, project, project.ID)
	if err != nil {
		return s.discardRecord(ctx, recordKey, err)
	}
	if !reserved {
		return s.discardRecord(ctx, recordKey,
			&ProjectAlreadyExistsError{TenantID: project.TenantID, Name: project.Name})
	}

	// No confirmation read follows, and none is needed. Winning step 2 is
	// final because the only predicate that can take this reservation away is
	// "the holder has no record", and step 1 already wrote ours.
	return nil
}

// discardRecord removes the record this create wrote after the create lost the
// name, and returns cause.
//
// UNGUARDED, unlike releaseNameReservation, and for the opposite reason: a
// record key is won by exactly one create — the PutIfAbsent in step 1 decided
// that — so there is no second writer whose value this could remove. Nothing
// references the record either, because the name never named it.
func (s *projectStore) discardRecord(ctx context.Context, recordKey string, cause error) error {
	if err := s.kv.Delete(ctx, recordKey); err != nil {
		return &ProjectStoreError{
			Message: cause.Error() + " (record discard failed: " + err.Error() + ")",
		}
	}
	return cause
}

// guarded reports whether the backing store can decide a contested write.
//
// Checked by every path that claims or releases a name — create, rename and
// delete all do — so a store without the capability refuses up front instead of
// dereferencing a nil capability partway through a two-key sequence.
func (s *projectStore) guarded() error {
	if s.creator == nil || s.deleter == nil {
		return &ProjectStoreError{
			Message: "name uniqueness needs a store that can decide it; this one cannot guard a write",
		}
	}
	return nil
}

// reserveName claims a tenant-scoped project name, healing a reservation whose
// project no longer exists.
//
// HEALING FIRES ON ONE CONDITION ONLY: the reservation names a project whose
// RECORD IS ABSENT. THAT PREDICATE IS DECIDABLE ONLY BECAUSE OF THE WRITE
// ORDER create USES. A reservation is published after its project's record, so
// a live holder — whether it has returned or is still mid-create — always has
// a record. A holder with no record therefore cannot be live, and the single
// writer that produces that state is Delete, between removing the record and
// removing the name. Healing it hands back a name whose project is gone.
//
// THE ORDER IS LOAD-BEARING, NOT INCIDENTAL. Reserving first was the obvious
// shape — it makes a crash leave a healable reservation rather than an
// unreachable project — but it also opens a window in which a creator that has
// merely not written its record yet is INDISTINGUISHABLE from a crashed one,
// and this heal takes its name. Both nodes then write their own, uncontested
// record keys, and two projects answer to one name. No confirmation read
// closes that: a post-write re-read of the owner is not atomic with the healer,
// so the healer can land after it and steal a name a create has already
// returned success on. The window is removed rather than narrowed, and the
// invariant it leaves is exact:
//
//	A CREATOR THAT HAS NOT CRASHED CANNOT HAVE ITS RESERVATION TAKEN.
//
// What that costs, stated because it is real: a crash between the record write
// and the reservation leaves an ORPHAN RECORD — a project reachable by ID and
// by ListByTenant, absent from the name index, whose name some later create is
// free to take. That residue is inert. It refuses nobody a name, it cannot be
// reached by GetByName, and it is visible to an operator, where the orphan
// reservation it replaces was a correctness defect. The create path already
// leaked exactly this record when a crash landed mid-rollback, so this widens
// a residue the store already tolerated rather than introducing a new kind.
// Reaping it belongs with the rename residue below, and for the same reason: a
// create between its two writes has the same key state, so only liveness
// evidence separates them.
//
// IT DELIBERATELY DOES NOT HEAL A NAME-MISMATCH. A reservation N naming a live
// project P whose current name is M != N has exactly two causes, and they are
// INDISTINGUISHABLE: a rename toward N in flight (reservation written, record
// not yet updated) and a rename away from N that crashed before releasing the
// old reservation. In both, N names P, P.Name is M, and M's reservation also
// names P — byte-identical states, so no read sequence separates them. Healing
// on that predicate would kill a live rename about half the time it fired.
//
// The residue is therefore a crashed rename squatting its old name until
// something with independent liveness evidence clears it: a reservation whose
// project is live under a different name, with no create or rename in flight,
// is an invariant violation. No pass that clears it exists yet; until one
// does, an operator can delete the name-index entry by hand.
//
// The cost, stated because it is real: one name per crashed rename is refused
// until reaped. Bounded, visible — the caller gets a typed conflict naming the
// squatter — and it errs toward refusing a name rather than handing one
// project's name to another, which is the direction this whole family is chosen
// for.
//
// A rename's reservation now carries pending/committed state: it writes hold,
// a pendingNameHold unique to the call, and commits it to the bare project ID
// with a guarded swap only after its record swap lands. A crash between the
// two leaves a pending hold. When the record already carries the name, the
// hold resolves itself: GetByName answers it, and the next rename or delete
// releases it. When the swap never landed, the pending hold carries an expiry
// (renameHoldTTL): until it passes, the hold refuses the name to every other
// project and to further renames of this one; once it passes, the next rename
// or create of the name clears it, and the start-up pass
// ClearExpiredNameHolds clears it at boot.
//
// hold is the value to write: the bare project ID for create, a pending hold
// for rename. It returns two answers. reserved reports that nameKey now names
// this project. fresh reports that THIS call wrote the entry (a successful
// PutIfAbsent, first try or after healing); it is false when the key already
// held a committed entry for this project, written by another writer —
// typically a concurrent rename of the same project on another node whose swap
// has already landed. Only a fresh reservation is this call's to give back,
// and the caller gives it back by deleting exactly hold. A PENDING hold for
// this project that another call wrote is refused with a ProjectStoreError:
// only its creator may land a rename to this name, so this call must not swap.
func (s *projectStore) reserveName(ctx context.Context, nameKey string, project *Project, hold string) (reserved, fresh bool, err error) {
	claimed, err := s.creator.PutIfAbsent(ctx, nameKey, []byte(hold))
	if err != nil {
		return false, false, &ProjectStoreError{Message: "failed to reserve project name: " + err.Error()}
	}
	if claimed {
		return true, true, nil
	}

	holder, raw, err := s.nameOwner(ctx, nameKey)
	if err != nil {
		return false, false, err
	}
	if holder == "" {
		return false, false, nil
	}
	expired, err := s.expiredHold(ctx, project.TenantID, project.Name, raw)
	if err != nil {
		return false, false, err
	}
	if expired {
		// A rename crashed before its swap landed and its hold has expired:
		// clear exactly that hold and claim the name, both halves guarded.
		removed, err := s.deleter.CompareAndDelete(ctx, nameKey, []byte(raw))
		if err != nil {
			return false, false, &ProjectStoreError{Message: "failed to clear an expired project name hold: " + err.Error()}
		}
		if !removed {
			return false, false, nil
		}
		claimed, err = s.creator.PutIfAbsent(ctx, nameKey, []byte(hold))
		if err != nil {
			return false, false, &ProjectStoreError{Message: "failed to reserve project name: " + err.Error()}
		}
		return claimed, claimed, nil
	}
	if holder == project.ID {
		if raw != project.ID {
			// Another call's rename of this project to this name is in
			// flight, or crashed before its record swap landed.
			return false, false, &ProjectStoreError{Message: "project is being renamed by another writer; retry the update"}
		}
		// Committed for this project by another writer: reserved, but not
		// fresh, so this call must never release it.
		return true, false, nil
	}

	abandoned, err := s.reservationAbandoned(ctx, project.TenantID, holder)
	if err != nil {
		return false, false, err
	}
	if !abandoned {
		return false, false, nil
	}

	// Both halves guarded: the delete removes only the exact reservation this
	// caller observed, and the re-claim cannot overwrite whatever replaced it.
	removed, err := s.deleter.CompareAndDelete(ctx, nameKey, []byte(raw))
	if err != nil {
		return false, false, &ProjectStoreError{Message: "failed to clear an abandoned project name: " + err.Error()}
	}
	if !removed {
		return false, false, nil
	}
	claimed, err = s.creator.PutIfAbsent(ctx, nameKey, []byte(hold))
	if err != nil {
		return false, false, &ProjectStoreError{Message: "failed to reserve project name: " + err.Error()}
	}
	return claimed, claimed, nil
}

// reservationAbandoned reports whether a reservation names a project with no
// record.
//
// Under create's record-before-name ordering that is decidable evidence, not a
// guess: every live holder has a record by the time its reservation exists, so
// a holder without one is a project that has been deleted. See reserveName.
func (s *projectStore) reservationAbandoned(ctx context.Context, tenantID, holderID string) (bool, error) {
	holderKey, keyErr := projectRecordKey(tenantID, holderID)
	if keyErr != nil {
		// The reservation holds a value that is not even a legal key segment,
		// so nothing it names can be loaded.
		return true, nil
	}
	exists, err := s.kv.Exists(ctx, holderKey)
	if err != nil {
		return false, &ProjectStoreError{Message: "failed to probe a project name holder: " + err.Error()}
	}
	return !exists, nil
}

// expiredHold reports whether raw, the value at the name key of name in
// tenantID, is a rename's pending hold that may be cleared: its expiry has
// passed and its rename never landed, meaning the holder's record is gone or
// does not carry the name. A hold whose record already carries the name is a
// landed rename's residue and stays; resolving it is the rename's own commit.
func (s *projectStore) expiredHold(ctx context.Context, tenantID, name, raw string) (bool, error) {
	holderID, pending, expiresAt := nameHolder(raw)
	if !pending || s.now().Before(expiresAt) {
		return false, nil
	}
	recordKey, keyErr := projectRecordKey(tenantID, holderID)
	if keyErr != nil {
		// The hold names a value that is not even a legal key segment, so no
		// record can carry the name for it.
		return true, nil
	}
	holder, err := s.load(ctx, recordKey, tenantID, holderID)
	if err != nil {
		var notFound *ProjectStoreNotFoundError
		if errors.As(err, &notFound) {
			return true, nil
		}
		return false, err
	}
	return holder.Name != name, nil
}

// ClearExpiredNameHolds is the start-up pass over the name index: it clears
// every expired pending rename hold whose rename never landed, and returns how
// many it removed. Each removal is a guarded delete of the exact hold it
// re-read under the tenant's name lock, so it never removes a hold a live
// rename has replaced, nor one whose expiry has not passed.
func (s *projectStore) ClearExpiredNameHolds(ctx context.Context) (int, error) {
	if s.deleter == nil {
		return 0, &ProjectStoreError{Message: "clearing expired name holds requires a guarded delete"}
	}

	type candidate struct{ key, raw string }
	var candidates []candidate
	now := s.now()
	err := s.kv.Scan(ctx, projectNameKeyspace, func(key string, value []byte) error {
		raw := string(value)
		if _, pending, expiresAt := nameHolder(raw); pending && !now.Before(expiresAt) {
			candidates = append(candidates, candidate{key: key, raw: raw})
		}
		return nil
	})
	if err != nil {
		return 0, &ProjectStoreError{Message: "failed to scan the project name index: " + err.Error()}
	}

	// Every candidate is tried, and every failure is kept: one bad hold must
	// neither stop the pass nor hide the others' failures.
	cleared := 0
	var failures []error
	for _, c := range candidates {
		removed, err := s.clearExpiredNameHold(ctx, c.key, c.raw)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if removed {
			cleared++
		}
	}
	if len(failures) > 0 {
		return cleared, fmt.Errorf("%d of %d expired project name holds could not be cleared: %w",
			len(failures), len(candidates), errors.Join(failures...))
	}
	return cleared, nil
}

// clearExpiredNameHold clears one start-up pass candidate under its tenant's
// name lock, provided the key still holds raw and raw is still an expired
// hold of a rename that never landed.
func (s *projectStore) clearExpiredNameHold(ctx context.Context, key, raw string) (bool, error) {
	// A name key is projectNameKeyspace + tenantID + keySeparator + name;
	// neither segment may contain keySeparator, and the rebuild below
	// rejects any key that does not have exactly that shape.
	tenantID, name, ok := strings.Cut(strings.TrimPrefix(key, projectNameKeyspace), keySeparator)
	if !ok || tenantID == "" {
		return false, nil
	}
	if rebuilt, keyErr := projectNameIndexKey(tenantID, name); keyErr != nil || rebuilt != key {
		return false, nil
	}
	scope, err := projectNameScope(tenantID)
	if err != nil {
		return false, &ProjectStoreError{Message: "failed to scope the expired project name hold " + key + ": " + err.Error()}
	}

	unlock := s.nameMu.lock(scope)
	defer unlock()

	_, current, err := s.nameOwner(ctx, key)
	if err != nil {
		return false, err
	}
	if current != raw {
		return false, nil
	}
	expired, err := s.expiredHold(ctx, tenantID, name, raw)
	if err != nil || !expired {
		return false, err
	}
	removed, err := s.deleter.CompareAndDelete(ctx, key, []byte(raw))
	if err != nil {
		return false, &ProjectStoreError{Message: "failed to clear an expired project name hold: " + err.Error()}
	}
	return removed, nil
}

// releaseNameReservation gives back a reservation this caller made, and returns
// cause.
//
// GUARDED, because a read followed by a delete is half a primitive. An
// unguarded release can remove a reservation another node legitimately took in
// the interim, handing that node's name away while it believes it holds one
// (go-qrdb#41). CompareAndDelete releases only while the name still names this
// project; a release that arrives late does nothing, which is exactly when it
// must do nothing.
func (s *projectStore) releaseNameReservation(ctx context.Context, nameKey, value string, cause error) error {
	if _, err := s.deleter.CompareAndDelete(ctx, nameKey, []byte(value)); err != nil {
		return &ProjectStoreError{
			Message: cause.Error() + " (name reservation release failed: " + err.Error() + ")",
		}
	}
	return cause
}

// =============================================================================
// Get / GetByName
// =============================================================================

// Get retrieves a project by its ID within the given tenant.
func (s *projectStore) Get(ctx context.Context, tenantID, projectID string) (*Project, error) {
	ctx = projectTenantContext(ctx, tenantID)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.ready(); err != nil {
		return nil, err
	}
	recordKey, err := projectRecordKey(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	return s.load(ctx, recordKey, tenantID, projectID)
}

// GetByName retrieves a project by its name within the given tenant.
func (s *projectStore) GetByName(ctx context.Context, tenantID, name string) (*Project, error) {
	ctx = projectTenantContext(ctx, tenantID)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.ready(); err != nil {
		return nil, err
	}
	nameKey, err := projectNameIndexKey(tenantID, name)
	if err != nil {
		return nil, err
	}

	projectID, raw, err := s.nameOwner(ctx, nameKey)
	if err != nil {
		return nil, err
	}
	if projectID == "" {
		return nil, &ProjectStoreNotFoundError{TenantID: tenantID, Name: name}
	}

	recordKey, err := projectRecordKey(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	project, err := s.load(ctx, recordKey, tenantID, projectID)
	if err != nil {
		var notFound *ProjectStoreNotFoundError
		if errors.As(err, &notFound) {
			// The index outlived its record. Report the lookup the caller
			// actually made.
			return nil, &ProjectStoreNotFoundError{TenantID: tenantID, ProjectID: projectID, Name: name}
		}
		return nil, err
	}
	// A pending hold is a rename still in flight (or one that lost): the name
	// is the project's only once its record carries it.
	if raw != projectID && project.Name != name {
		return nil, &ProjectStoreNotFoundError{TenantID: tenantID, Name: name}
	}
	return project, nil
}

// load reads and decodes one project record.
func (s *projectStore) load(ctx context.Context, recordKey, tenantID, projectID string) (*Project, error) {
	project, _, err := s.loadRaw(ctx, recordKey, tenantID, projectID)
	return project, err
}

// loadRaw is load that also returns the exact bytes read, for a guarded
// write or delete on them.
func (s *projectStore) loadRaw(ctx context.Context, recordKey, tenantID, projectID string) (*Project, []byte, error) {
	data, err := s.kv.Get(ctx, recordKey)
	if err != nil {
		if qerrors.IsNotFound(err) {
			return nil, nil, &ProjectStoreNotFoundError{TenantID: tenantID, ProjectID: projectID}
		}
		return nil, nil, &ProjectStoreError{Message: "failed to read project: " + err.Error()}
	}
	if data == nil {
		return nil, nil, &ProjectStoreNotFoundError{TenantID: tenantID, ProjectID: projectID}
	}

	var project Project
	if err := json.Unmarshal(data, &project); err != nil {
		return nil, nil, &ProjectStoreError{Message: "failed to unmarshal project: " + err.Error()}
	}

	// Defence in depth. The key already scopes the read to tenantID, so a
	// record whose body names a different tenant means the key layout was
	// corrupted or bypassed. Report it as absent rather than returning another
	// tenant's data to this caller.
	if project.TenantID != tenantID {
		return nil, nil, &ProjectStoreNotFoundError{TenantID: tenantID, ProjectID: projectID}
	}

	return &project, data, nil
}

// nameOwner returns the project ID holding a name reservation and the exact
// value stored for it, or two empty strings if the name is free. The value is
// either the bare project ID (a committed entry) or a rename's pending hold
// (see pendingNameHold); a guarded delete must name the value, not the holder.
func (s *projectStore) nameOwner(ctx context.Context, nameKey string) (holder, raw string, err error) {
	data, err := s.kv.Get(ctx, nameKey)
	if err != nil {
		if qerrors.IsNotFound(err) {
			return "", "", nil
		}
		return "", "", &ProjectStoreError{Message: "failed to read project name index: " + err.Error()}
	}
	raw = string(data)
	holder, _, _ = nameHolder(raw)
	return holder, raw, nil
}

// renameHoldMarker marks a name-index value as a rename's pending hold.
const renameHoldMarker = "renaming"

// renameHoldTTL bounds a rename's pending hold. A rename's record swap is one
// guarded write made right after the hold is taken, so a hold older than this
// belongs to a rename that crashed before its swap landed.
const renameHoldTTL = 2 * time.Minute

// pendingNameHold is the name-index value a rename writes before its record
// swap lands: projectID/renaming/expiry/token, unique to the call. The hold
// carries its own expiry (UnixNano, base 10); once it passes, the hold is a
// crashed rename's and may be cleared (expiredHold). A project ID can
// never contain keySeparator (validateKeySegment), so no committed entry is
// ever equal to a pending hold, and a guarded delete of the hold can remove
// only the entry this call wrote — never another writer's committed entry
// for the same project.
func pendingNameHold(projectID, token string, expiresAt time.Time) string {
	return projectID + keySeparator + renameHoldMarker + keySeparator +
		strconv.FormatInt(expiresAt.UnixNano(), 10) + keySeparator + token
}

// nameHolder reads a name-index value: the project ID it names, and whether
// it is a rename's pending hold rather than a committed entry, and when the
// hold expires. Only the exact pendingNameHold shape is a pending hold, with
// the expiry it carries. Any other value is returned whole, so a corrupt value
// still fails key validation where it is used.
func nameHolder(value string) (projectID string, pending bool, expiresAt time.Time) {
	parts := strings.Split(value, keySeparator)
	if len(parts) == 4 && parts[0] != "" && parts[1] == renameHoldMarker && parts[3] != "" {
		nanos, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			return value, false, time.Time{}
		}
		return parts[0], true, time.Unix(0, nanos)
	}
	return value, false, time.Time{}
}

// newRenameToken returns a random token that makes one rename's pending hold
// unique.
func newRenameToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// releaseNameEntry removes nameKey's entry only when it names projectID,
// deleting the exact value read so a hold another project wrote since is
// left alone. A committed entry or a pending hold of this project both go:
// a pending hold whose holder already carries the name is the residue of a
// rename that crashed after its swap landed.
func (s *projectStore) releaseNameEntry(ctx context.Context, nameKey, projectID string) error {
	holder, raw, err := s.nameOwner(ctx, nameKey)
	if err != nil {
		return err
	}
	if holder != projectID {
		return nil
	}
	_, err = s.deleter.CompareAndDelete(ctx, nameKey, []byte(raw))
	return err
}

// =============================================================================
// Update
// =============================================================================

// Update replaces the stored project, re-pointing the name index on rename.
func (s *projectStore) Update(ctx context.Context, project *Project) error {
	var tenantID, projectID string
	if project != nil {
		tenantID, projectID = project.TenantID, project.ID
	}
	err := s.update(ctx, project)
	s.audit(ctx, AuditActionUpdate, tenantID, projectID, err)
	return err
}

func (s *projectStore) update(ctx context.Context, project *Project) error {
	if project != nil {
		ctx = projectTenantContext(ctx, project.TenantID)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.ready(); err != nil {
		return err
	}
	if project == nil {
		return &ProjectInvalidError{Message: "project must not be nil"}
	}

	recordKey, err := projectRecordKey(project.TenantID, project.ID)
	if err != nil {
		return err
	}

	// Every update, a rename or not, ends in a guarded write: refuse a store
	// that cannot guard one before choosing a path.
	if s.swapper == nil {
		return &ProjectStoreError{Message: "updating a project needs a store that can guard a write"}
	}

	unlockRecord := s.recordMu.lock(recordKey)
	defer unlockRecord()

	// The caller's own name and creation time, kept apart from the values a
	// round adopts from the stored record, so a retry after a lost swap
	// adopts them from the record it reloaded and not from a stale one.
	requestedName := project.Name
	requestedCreatedAt := project.CreatedAt

	// recordMu only serializes this process. Another node's MarkDeleting (or
	// update) can land between the read below and the write, so the write is
	// a compare-and-swap on the bytes this round read: a lost swap reloads
	// and decides again, and a reload that finds the project deleting refuses
	// (go-quicbaas#3109).
	for round := 0; round < updateSwapRounds; round++ {
		current, raw, err := s.loadRaw(ctx, recordKey, project.TenantID, project.ID)
		if err != nil {
			return err
		}
		// A delete has begun tearing the workspace down: no change may land
		// on the record, or it would outlive its workspace (go-quicbaas#1679).
		if current.Provisioning.State == ProvisioningStateDeleting {
			return &ProjectDeletingError{TenantID: project.TenantID, ProjectID: project.ID}
		}
		// A change of declared state is a class write by the project's
		// manager only; a platform status write is not one. Neither changes
		// the recorded class.
		if !projectPlatformWrite(ctx) {
			if err := checkProjectWriter(ctx, current.Writer, writerclass.OpUpdate, current.Name); err != nil {
				return err
			}
		}
		project.Writer = current.Writer

		// An empty name means "leave the name alone". Adopting the stored
		// name keeps the record and its index entry in agreement.
		project.Name = requestedName
		if project.Name == "" {
			project.Name = current.Name
		}
		project.CreatedAt = requestedCreatedAt
		if project.CreatedAt.IsZero() {
			project.CreatedAt = current.CreatedAt
		}
		project.UpdatedAt = time.Now().UTC()
		if !project.UpdatedAt.After(current.UpdatedAt) {
			project.UpdatedAt = current.UpdatedAt.Add(time.Nanosecond)
		}

		var swapped bool
		if project.Name == current.Name {
			swapped, err = s.swapRecord(ctx, recordKey, raw, project)
		} else {
			swapped, err = s.rename(ctx, recordKey, current.Name, raw, project)
		}
		if err != nil {
			return err
		}
		if swapped {
			return nil
		}
	}
	return &ProjectStoreError{Message: "project kept changing while it was being updated; retry the update"}
}

// updateSwapRounds bounds update's compare-and-swap retry, as
// settleDeleteRounds bounds SettleDelete's.
const updateSwapRounds = 8

// swapRecord writes project over the record only if the record still holds
// expected, the bytes the caller read. It reports false, with no error, when
// another writer changed the record first. A store with no guarded swap is
// refused with a ProjectStoreError: an unconditional write would overwrite a
// change another node made after the read (a MarkDeleting, a rename), and
// recordMu guards only this process.
func (s *projectStore) swapRecord(ctx context.Context, recordKey string, expected []byte, project *Project) (bool, error) {
	if s.swapper == nil {
		return false, &ProjectStoreError{Message: "updating a project needs a store that can guard a write"}
	}
	encoded, perr := marshalProject(project)
	if perr != nil {
		return false, perr
	}
	swapped, err := s.swapper.CompareAndSwap(ctx, recordKey, expected, encoded)
	if err != nil {
		return false, &ProjectStoreError{Message: "failed to write project: " + err.Error()}
	}
	return swapped, nil
}

// rename re-points the tenant's name index at project while writing the new
// record body. The tenant's name scope is held throughout so no other project
// can claim the same name mid-sequence (in this process; across nodes the
// guarded writes below decide).
//
// The new name is reserved with a pending hold unique to this call
// (pendingNameHold), not the bare project ID. A lost or failed record swap
// deletes exactly that hold, so it can never remove another writer's entry —
// in particular the committed entry of a concurrent rename of the same
// project to the same name whose swap landed. A won swap commits the hold to
// the project ID with a guarded swap. A crash between the record swap and
// that commit leaves the pending hold; see reserveName for what it costs.
func (s *projectStore) rename(ctx context.Context, recordKey, oldName string, expected []byte, project *Project) (bool, error) {
	newNameKey, err := projectNameIndexKey(project.TenantID, project.Name)
	if err != nil {
		return false, err
	}
	nameScope, err := projectNameScope(project.TenantID)
	if err != nil {
		return false, err
	}

	if err := s.guarded(); err != nil {
		return false, err
	}
	if s.transactor == nil {
		return false, kvstore.ErrNoTransaction
	}

	token, err := newRenameToken()
	if err != nil {
		return false, &ProjectStoreError{Message: "failed to make a rename token: " + err.Error()}
	}
	hold := pendingNameHold(project.ID, token, s.now().Add(renameHoldTTL))

	unlockName := s.nameMu.lock(nameScope)
	defer unlockName()

	reserved, fresh, reserveErr := s.reserveName(ctx, newNameKey, project, hold)
	if reserveErr != nil {
		return false, reserveErr
	}
	if !reserved {
		return false, &ProjectAlreadyExistsError{TenantID: project.TenantID, Name: project.Name}
	}
	encoded, perr := marshalProject(project)
	if perr != nil {
		if !fresh {
			return false, perr
		}
		return false, s.releaseNameReservation(ctx, newNameKey, hold, perr)
	}

	// ONE transaction commits the renamed record and the name, fenced on the
	// name still holding what this call found there — its own pending hold,
	// or the entry another writer already committed for this project — and on
	// the record still holding the bytes update read. If the hold expired
	// while the rename stalled and another writer cleared or took the name,
	// the compare fails and nothing is written: the record never carries a
	// name it does not hold.
	nameGuard := []byte(project.ID)
	if fresh {
		nameGuard = []byte(hold)
	}
	committed, err := s.transactor.CommitIfCurrent(ctx,
		map[string][]byte{newNameKey: nameGuard, recordKey: expected},
		map[string][]byte{recordKey: encoded, newNameKey: []byte(project.ID)},
	)
	if err != nil {
		cause := &ProjectStoreError{Message: "failed to write project: " + err.Error()}
		if !fresh {
			return false, cause
		}
		return false, s.releaseNameReservation(ctx, newNameKey, hold, cause)
	}
	if !committed {
		if !fresh {
			// The name was another writer's commit for this project; the
			// next round reloads and decides again.
			return false, nil
		}
		_, raw, err := s.nameOwner(ctx, newNameKey)
		if err != nil {
			return false, err
		}
		if raw != hold {
			// This call's hold is gone: it expired and another writer
			// cleared it and may have claimed the name.
			return false, &ProjectAlreadyExistsError{TenantID: project.TenantID, Name: project.Name}
		}
		// Another writer changed the record after update read it. Release
		// the hold this call made — the delete names it exactly, so a
		// committed entry another writer made is never removed — and let the
		// next round reload and reserve again if the rename still applies.
		if _, err := s.deleter.CompareAndDelete(ctx, newNameKey, []byte(hold)); err != nil {
			return false, &ProjectStoreError{Message: "failed to release project name after a lost update: " + err.Error()}
		}
		return false, nil
	}

	// The old reservation is only removed once the rename is durable, so a
	// failure above always leaves the project reachable under its old name.
	oldNameKey, err := projectNameIndexKey(project.TenantID, oldName)
	if err != nil {
		// A stored name that is not a valid key segment never had an index
		// entry, so there is nothing to remove.
		return true, nil
	}
	// GUARDED, for the reason releaseNameReservation gives: an unguarded delete
	// here releases whatever holds the old name, which after a slow rename may
	// be a DIFFERENT project that legitimately claimed it. releaseNameEntry
	// deletes only the exact value it read, and only when it names this
	// project — a committed entry, or the pending hold of an earlier rename
	// that crashed after its swap landed.
	//
	// A crash between the record write above and this release leaves the old
	// name reserved for a project that no longer answers to it. That residue is
	// deliberately NOT auto-healed — see reserveName for why it cannot be, and
	// whose job it is.
	if err := s.releaseNameEntry(ctx, oldNameKey, project.ID); err != nil {
		return true, &ProjectStoreError{Message: "failed to release previous project name: " + err.Error()}
	}
	return true, nil
}

// marshalProject encodes a project record.
func marshalProject(project *Project) ([]byte, *ProjectStoreError) {
	data, err := json.Marshal(project)
	if err != nil {
		return nil, &ProjectStoreError{Message: "failed to marshal project: " + err.Error()}
	}
	return data, nil
}

// =============================================================================
// Delete
// =============================================================================

// Delete removes a project and releases its name reservation.
func (s *projectStore) Delete(ctx context.Context, tenantID, projectID string) error {
	err := s.remove(ctx, tenantID, projectID, nil)
	s.audit(ctx, AuditActionDelete, tenantID, projectID, err)
	return err
}

// DeleteIfUnchanged deletes the project only while its record still carries
// the UpdatedAt the caller read (readAt); see ProjectVersionedDeleter.
func (s *projectStore) DeleteIfUnchanged(ctx context.Context, tenantID, projectID string, readAt time.Time) error {
	err := s.remove(ctx, tenantID, projectID, &readAt)
	s.audit(ctx, AuditActionDelete, tenantID, projectID, err)
	return err
}

// MarkDeleting implements ProjectDeletingMarker. The record moves to the
// deleting state only while it carries the version the caller read; the
// swap is guarded on the bytes read, under the record lock, so no update
// can slip between the check and the write. A record already deleting is
// re-stamped from any version: it is a delete's own earlier mark, and a
// retried delete must be able to finish it.
func (s *projectStore) MarkDeleting(ctx context.Context, tenantID, projectID string, readAt time.Time) (time.Time, error) {
	ctx = projectTenantContext(ctx, tenantID)
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	if err := s.ready(); err != nil {
		return time.Time{}, err
	}
	if s.swapper == nil {
		return time.Time{}, &ProjectStoreError{Message: "marking a project deleting needs a store that can guard a write"}
	}
	recordKey, err := projectRecordKey(tenantID, projectID)
	if err != nil {
		return time.Time{}, err
	}

	unlockRecord := s.recordMu.lock(recordKey)
	defer unlockRecord()

	current, raw, err := s.loadRaw(ctx, recordKey, tenantID, projectID)
	if err != nil {
		return time.Time{}, err
	}
	// Marking a project deleting begins its delete: a class write by its
	// manager only.
	if err := checkProjectWriter(ctx, current.Writer, writerclass.OpDelete, current.Name); err != nil {
		return time.Time{}, err
	}
	if current.Provisioning.State != ProvisioningStateDeleting && !current.UpdatedAt.Equal(readAt) {
		return time.Time{}, &ProjectStoreError{Message: "project changed after the delete read it; retry the delete"}
	}

	next := *current
	now := time.Now().UTC()
	if !now.After(current.UpdatedAt) {
		now = current.UpdatedAt.Add(time.Nanosecond)
	}
	next.UpdatedAt = now
	next.Provisioning.State = ProvisioningStateDeleting
	next.Provisioning.Error = ""
	next.Provisioning.UpdatedAt = now
	encoded, perr := marshalProject(&next)
	if perr != nil {
		return time.Time{}, perr
	}
	swapped, err := s.swapper.CompareAndSwap(ctx, recordKey, raw, encoded)
	if err != nil {
		return time.Time{}, &ProjectStoreError{Message: "failed to mark project deleting: " + err.Error()}
	}
	if !swapped {
		return time.Time{}, &ProjectStoreError{Message: "project changed while it was being marked deleting; retry the delete"}
	}
	return now, nil
}

func (s *projectStore) remove(ctx context.Context, tenantID, projectID string, readAt *time.Time) error {
	ctx = projectTenantContext(ctx, tenantID)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.ready(); err != nil {
		return err
	}

	recordKey, err := projectRecordKey(tenantID, projectID)
	if err != nil {
		return err
	}

	// The name release below is guarded, so a store that cannot guard a write
	// is refused before the record is touched rather than halfway through.
	if err := s.guarded(); err != nil {
		return err
	}

	unlockRecord := s.recordMu.lock(recordKey)
	defer unlockRecord()

	current, raw, err := s.loadRaw(ctx, recordKey, tenantID, projectID)
	if err != nil {
		return err
	}
	// A delete is a class write by the project's manager only.
	if err := checkProjectWriter(ctx, current.Writer, writerclass.OpDelete, current.Name); err != nil {
		return err
	}
	// A delete whose fence was taken over while it stalled must not remove a
	// record another delete settled in place since: the bytes read here may
	// postdate that settlement, the version the caller read before its fence
	// does not.
	if readAt != nil && !current.UpdatedAt.Equal(*readAt) {
		return &ProjectStoreError{Message: "project changed after the delete read it; retry the delete"}
	}

	// GUARDED on the bytes read, so a delete whose outcome is unknown can be
	// settled: once SettleDelete moves the record to other bytes, the pending
	// delete can never apply.
	deleted, err := s.deleter.CompareAndDelete(ctx, recordKey, raw)
	if err != nil {
		return &ProjectStoreError{Message: "failed to delete project: " + err.Error()}
	}
	if !deleted {
		// The record changed after the read; the name stays reserved.
		return &ProjectStoreError{Message: "project changed while it was being deleted; retry the delete"}
	}

	// A leftover reservation would resolve to a missing record, which reads as
	// "not found"; a leftover record with no reservation would be invisible to
	// GetByName. The record is therefore removed first.
	nameKey, err := projectNameIndexKey(tenantID, current.Name)
	if err != nil {
		// A stored name that is not a valid key segment never had an index
		// entry, so there is nothing to remove.
		return nil
	}

	nameScope, err := projectNameScope(tenantID)
	if err != nil {
		return err
	}
	unlockName := s.nameMu.lock(nameScope)
	defer unlockName()

	// GUARDED, for the reason releaseNameReservation gives. Once the record is
	// gone a concurrent create correctly heals the reservation naming this
	// project and claims the name for its own; an unguarded delete here would
	// then remove that LIVE project's reservation (go-qrdb#41). A false result
	// means the name already belongs to someone else, which is a no-op success:
	// this project's record is gone either way. releaseNameEntry deletes the
	// exact value it read, so a pending hold this project left also goes.
	if err := s.releaseNameEntry(ctx, nameKey, projectID); err != nil {
		return &ProjectStoreError{Message: "failed to release project name: " + err.Error()}
	}
	return nil
}

// settleDeleteRounds bounds how often SettleDelete re-reads a record that
// moved under its swap.
const settleDeleteRounds = 8

// SettleDelete implements ProjectDeleteSettler.
func (s *projectStore) SettleDelete(ctx context.Context, tenantID, projectID string) (bool, error) {
	ctx = projectTenantContext(ctx, tenantID)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := s.ready(); err != nil {
		return false, err
	}
	if s.swapper == nil || s.deleter == nil {
		return false, &ProjectStoreError{Message: "settling a failed delete needs a store that can guard a write"}
	}
	recordKey, err := projectRecordKey(tenantID, projectID)
	if err != nil {
		return false, err
	}

	unlockRecord := s.recordMu.lock(recordKey)
	defer unlockRecord()

	for round := 0; round < settleDeleteRounds; round++ {
		project, raw, err := s.loadRaw(ctx, recordKey, tenantID, projectID)
		if err != nil {
			var notFound *ProjectStoreNotFoundError
			if errors.As(err, &notFound) {
				return true, nil
			}
			return false, err
		}
		next := *project
		next.UpdatedAt = time.Now().UTC()
		if !next.UpdatedAt.After(project.UpdatedAt) {
			next.UpdatedAt = project.UpdatedAt.Add(time.Nanosecond)
		}
		encoded, perr := marshalProject(&next)
		if perr != nil {
			return false, perr
		}
		swapped, err := s.swapper.CompareAndSwap(ctx, recordKey, raw, encoded)
		if err != nil {
			return false, &ProjectStoreError{Message: "failed to settle project delete: " + err.Error()}
		}
		if swapped {
			return false, nil
		}
	}
	return false, &ProjectStoreError{Message: "project kept changing while its failed delete was settled; retry the delete"}
}

// =============================================================================
// ListByTenant
// =============================================================================

// ListByTenant returns every project owned by tenantID, in key order.
func (s *projectStore) ListByTenant(ctx context.Context, tenantID string) ([]*Project, error) {
	ctx = projectTenantContext(ctx, tenantID)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.ready(); err != nil {
		return nil, err
	}

	// The scan is bounded to this tenant's subtree, so no other tenant's
	// records are reachable from here.
	prefix, err := tenantPrefix(projectKeyspace, tenantID)
	if err != nil {
		return nil, projectKeyError(err)
	}

	var (
		projects  []*Project
		decodeErr error
	)
	scanErr := s.kv.Scan(ctx, prefix, func(key string, value []byte) error {
		if err := ctx.Err(); err != nil {
			decodeErr = err
			return err
		}
		var project Project
		if err := json.Unmarshal(value, &project); err != nil {
			decodeErr = &ProjectStoreError{
				Message: "failed to unmarshal project " + idFromKey(key, prefix) + ": " + err.Error(),
			}
			return decodeErr
		}
		if project.TenantID != tenantID {
			// Defence in depth against a corrupted key: a record filed under
			// this tenant that claims another owner is not this tenant's to
			// see.
			return nil
		}
		projects = append(projects, &project)
		return nil
	})
	// A callback failure is already a typed store error; anything else came
	// from the KV itself.
	if decodeErr != nil {
		return nil, decodeErr
	}
	if scanErr != nil {
		return nil, &ProjectStoreError{Message: "failed to list projects: " + scanErr.Error()}
	}

	return projects, nil
}

// =============================================================================
// Audit
// =============================================================================

// audit emits exactly one store event per mutating call. A denied or failed
// attempt is recorded with Success false, which is the signal an auditor needs
// to show that a change was attempted and rejected.
func (s *projectStore) audit(ctx context.Context, action, tenantID, projectID string, err error) {
	emitStoreAudit(ctx, s.auditor, StoreAuditEvent{
		TenantID:   tenantID,
		Resource:   AuditResourceProject,
		ResourceID: projectID,
		Action:     action,
		Success:    err == nil,
	})
}
