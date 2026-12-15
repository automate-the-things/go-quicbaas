// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

// Placement actuation: the layer that carries a spec out. The drift report
// says what differs; the actuator moves the work a report names, under the
// spec's disposition, and records every move it orders.
//
//   - It consumes a drift report and never re-derives one. It does re-read the
//     spec, and refuses a report whose generation or disposition is no longer
//     the stored spec's: a move is never made under an edit it predates.
//   - Fungible work (PlacementAutomatic) moves without asking. Custody work
//     (PlacementNeedsConsent) moves only behind a granted consent request,
//     and only when the actuator is built with custody moves enabled: until
//     the custody seam lands, custody specs are reported, not actuated
//     (design note, credential custody). Forbidden specs move nothing;
//     unclassified and unknown dispositions are refused.
//   - The destination is asked of admission immediately before the move. A
//     refusal is recorded, never overridden.
//   - The actuator, which decides, writes the ActuationRecord. The Relocator,
//     which only moves, is not trusted to.
//   - Each move is claimed in the shared store before it is ordered, so two
//     control-plane replicas sweeping one report order it once.
//
// Design: docs/agent-fleet/placement.md (slice P5).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

const (
	// actuationKeyspace holds the tenant-scoped actuation records, a sibling
	// of the spec and consent keyspaces.
	actuationKeyspace = "orch/placement-actuation/"
	// actuationClaimKeyspace holds the in-flight move claims.
	actuationClaimKeyspace = "orch/placement-claim/"
	// actuationIDDomain and actuationClaimDomain separate the record and
	// claim hashes from any other hash over the same fields.
	actuationIDDomain    = "quicbaas/placement-actuation/v1"
	actuationClaimDomain = "quicbaas/placement-claim/v1"

	// DefaultActuationClaimTTL is how long a move claim holds off another
	// replica. A claim older than this belongs to a replica that died
	// mid-move, and is taken over.
	DefaultActuationClaimTTL = 10 * time.Minute
)

// ActuationOutcome is the result of one move the actuator ordered or
// refused at admission.
type ActuationOutcome string

const (
	// ActuationRelocated: the Relocator carried the move out.
	ActuationRelocated ActuationOutcome = "relocated"
	// ActuationRelocateFailed: the Relocator returned an error.
	ActuationRelocateFailed ActuationOutcome = "relocate_failed"
	// ActuationAdmissionRefused: admission refused the destination; nothing
	// moved.
	ActuationAdmissionRefused ActuationOutcome = "admission_refused"
	// ActuationAdmissionFailed: admission could not answer; nothing moved.
	ActuationAdmissionFailed ActuationOutcome = "admission_failed"
)

func (o ActuationOutcome) known() bool {
	switch o {
	case ActuationRelocated, ActuationRelocateFailed, ActuationAdmissionRefused, ActuationAdmissionFailed:
		return true
	}
	return false
}

// Errors the actuation layer returns, matched with errors.Is.
var (
	ErrActuationInvalid       = errors.New("placement actuation: invalid record or filter")
	ErrActuationIncoherent    = errors.New("placement actuation: stored record does not match its id")
	ErrActuationRefused       = errors.New("placement actuation: report refused")
	ErrActuatorIncomplete     = errors.New("placement actuation: actuator needs a spec store, consent ledger, actuation ledger, relocator and admission check")
	ErrPlacementReconcilerNil = errors.New("placement actuation: reconciler needs a spec store, drift reporter and actuator")
)

// ActuationRecord is the decider's record of one move.
type ActuationRecord struct {
	// ID is the hash of the move and its outcome (actuationRecordID): a
	// move that failed and then succeeded leaves two records, and repeats
	// of one result collapse onto one.
	ID             string               `json:"id"`
	TenantID       string               `json:"tenant_id"`
	SpecName       string               `json:"spec_name"`
	SpecGeneration uint64               `json:"spec_generation"`
	Role           string               `json:"role"`
	Disposition    PlacementDisposition `json:"disposition"`
	WorkID         string               `json:"work_id"`
	From           string               `json:"from"`
	To             string               `json:"to"`
	Outcome        ActuationOutcome     `json:"outcome"`
	// Detail is the admission refusal or the relocation error.
	Detail string `json:"detail,omitempty"`
	// ConsentRequestID is the granted request a custody move was made
	// under; empty for an automatic move.
	ConsentRequestID string    `json:"consent_request_id,omitempty"`
	RecordedAt       time.Time `json:"recorded_at"`
}

// actuationRecordID hashes every field that identifies a move and its
// outcome, each length-prefixed so distinct records cannot collide.
func actuationRecordID(r *ActuationRecord) string {
	h := sha256.New()
	for _, field := range []string{
		actuationIDDomain, r.TenantID, r.SpecName, strconv.FormatUint(r.SpecGeneration, 10),
		r.Role, r.WorkID, r.From, r.To, string(r.Outcome),
	} {
		writeConsentField(h, field)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// validate refuses a record that does not name every field of its id.
func (r *ActuationRecord) validate() error {
	for _, f := range []struct{ name, value string }{
		{"tenant_id", r.TenantID}, {"spec_name", r.SpecName}, {"role", r.Role},
		{"work_id", r.WorkID}, {"from", r.From}, {"to", r.To},
	} {
		if f.value == "" {
			return &ActuationInvalidError{Field: f.name, Reason: "is empty"}
		}
	}
	if r.SpecGeneration == 0 {
		return &ActuationInvalidError{Field: "spec_generation", Reason: "is zero; a stored spec has a generation"}
	}
	if !r.Outcome.known() {
		return &ActuationInvalidError{Field: "outcome", Reason: fmt.Sprintf("is %q", r.Outcome)}
	}
	return nil
}

// ActuationFilter narrows ListActuations. Empty fields match everything.
type ActuationFilter struct {
	SpecName string           `json:"spec_name,omitempty"`
	WorkID   string           `json:"work_id,omitempty"`
	Outcome  ActuationOutcome `json:"outcome,omitempty"`
}

func (f *ActuationFilter) matches(r *ActuationRecord) bool {
	if f == nil {
		return true
	}
	return (f.SpecName == "" || f.SpecName == r.SpecName) &&
		(f.WorkID == "" || f.WorkID == r.WorkID) &&
		(f.Outcome == "" || f.Outcome == r.Outcome)
}

// ActuationLedger stores the actuator's records, per tenant. Records are
// never edited or deleted.
type ActuationLedger interface {
	// Record stores rec under its derived id and returns what is stored: a
	// repeat of a stored result returns the first record unchanged. An
	// incomplete record returns *ActuationInvalidError, and a stored record
	// that does not describe its key *ActuationIncoherentError.
	Record(ctx context.Context, rec *ActuationRecord) (*ActuationRecord, error)

	// List returns the tenant's records matching filter, ordered by
	// RecordedAt then id. A stored record that does not decode, or does not
	// describe its key, fails the list.
	List(ctx context.Context, tenantID string, filter *ActuationFilter) ([]*ActuationRecord, error)
}

type actuationLedger struct {
	kv      interfaces.KVStore
	creator guardedCreator
	now     func() time.Time
}

// NewActuationLedger returns an ActuationLedger over kv. kv must decide a
// guarded create (PutIfAbsent), so two replicas recording one result store
// one record; without it, or with a nil kv, it returns
// *PlacementStoreUnguardedError.
func NewActuationLedger(kv interfaces.KVStore) (ActuationLedger, error) {
	if kv == nil {
		return nil, &PlacementStoreUnguardedError{Missing: "a store"}
	}
	creator, ok := kv.(guardedCreator)
	if !ok {
		return nil, &PlacementStoreUnguardedError{Missing: "PutIfAbsent"}
	}
	return &actuationLedger{kv: kv, creator: creator, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (l *actuationLedger) Record(ctx context.Context, rec *ActuationRecord) (*ActuationRecord, error) {
	if rec == nil {
		return nil, &ActuationInvalidError{Field: "record", Reason: "is required"}
	}
	if err := rec.validate(); err != nil {
		return nil, err
	}
	stored := *rec
	stored.ID = actuationRecordID(&stored)
	if stored.RecordedAt.IsZero() {
		stored.RecordedAt = l.now()
	}
	key, err := entityKey(actuationKeyspace, stored.TenantID, "id", stored.ID)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(&stored)
	if err != nil {
		return nil, fmt.Errorf("placement actuation %q: encode: %w", stored.ID, err)
	}
	created, err := l.creator.PutIfAbsent(ctx, key, data)
	if err != nil {
		return nil, fmt.Errorf("placement actuation %q: create: %w", stored.ID, err)
	}
	if created {
		return &stored, nil
	}
	raw, err := l.kv.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("placement actuation %q: read existing: %w", stored.ID, err)
	}
	return decodeActuation(stored.TenantID, stored.ID, raw)
}

func (l *actuationLedger) List(ctx context.Context, tenantID string, filter *ActuationFilter) ([]*ActuationRecord, error) {
	if filter != nil && filter.Outcome != "" && !filter.Outcome.known() {
		return nil, &ActuationInvalidError{Field: "outcome", Reason: fmt.Sprintf("is %q", filter.Outcome)}
	}
	prefix, err := tenantPrefix(actuationKeyspace, tenantID)
	if err != nil {
		return nil, err
	}
	var records []*ActuationRecord
	err = l.kv.Scan(ctx, prefix, func(key string, value []byte) error {
		rec, err := decodeActuation(tenantID, idFromKey(key, prefix), value)
		if err != nil {
			return err
		}
		if filter.matches(rec) {
			records = append(records, rec)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("placement actuation: list tenant %q: %w", tenantID, err)
	}
	sort.Slice(records, func(i, j int) bool {
		if !records[i].RecordedAt.Equal(records[j].RecordedAt) {
			return records[i].RecordedAt.Before(records[j].RecordedAt)
		}
		return records[i].ID < records[j].ID
	})
	return records, nil
}

// decodeActuation decodes a record read from id's key in tenantID and
// refuses one that does not describe that key.
func decodeActuation(tenantID, id string, raw []byte) (*ActuationRecord, error) {
	if raw == nil {
		return nil, &ActuationIncoherentError{TenantID: tenantID, ID: id}
	}
	var rec ActuationRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("placement actuation %q: decode: %w", id, err)
	}
	if rec.TenantID != tenantID || rec.ID != id || rec.validate() != nil || actuationRecordID(&rec) != id {
		return nil, &ActuationIncoherentError{TenantID: tenantID, ID: id}
	}
	return &rec, nil
}

// PlacementRelocation is one move the actuator orders.
type PlacementRelocation struct {
	TenantID       string
	SpecName       string
	SpecGeneration uint64
	Role           string
	WorkID         string
	From           string
	To             string
	// ConsentRequestID is the granted request of a custody move.
	ConsentRequestID string
}

// Relocator carries a move out: the work leaves From and runs on To. The
// orchestration service implements it as a re-spawn with strict host
// affinity to To. It only moves; the actuator records.
type Relocator interface {
	Relocate(ctx context.Context, move PlacementRelocation) error
}

// PlacementDestinationAdmitter asks admission whether host may take one more
// job of role now. A nil refusal and a nil error admit; an error is not an
// admission.
type PlacementDestinationAdmitter interface {
	AdmitDestination(ctx context.Context, tenantID, role, host string) (*FleetNodeRefusal, error)
}

// ActuationSkipReason is why the actuator left a finding's work where it is.
type ActuationSkipReason string

const (
	// ActuationSkipForbidden: the spec's actuate is false.
	ActuationSkipForbidden ActuationSkipReason = "forbidden"
	// ActuationSkipNoCandidate: no admissible host other than the source.
	ActuationSkipNoCandidate ActuationSkipReason = "no_candidate"
	// ActuationSkipCustodyUnavailable: custody moves are not enabled.
	ActuationSkipCustodyUnavailable ActuationSkipReason = "custody_unavailable"
	// ActuationSkipConsentPending: the consent request is not answered.
	ActuationSkipConsentPending ActuationSkipReason = "consent_pending"
	// ActuationSkipConsentRefused: a person refused the move.
	ActuationSkipConsentRefused ActuationSkipReason = "consent_refused"
	// ActuationSkipClaimed: another replica holds the move's claim.
	ActuationSkipClaimed ActuationSkipReason = "claimed"
	// ActuationSkipNoDestination: admission refused every destination.
	ActuationSkipNoDestination ActuationSkipReason = "no_destination_admitted"
)

// ActuationSkip is one piece of work the actuator did not move, and why.
type ActuationSkip struct {
	WorkID string              `json:"work_id"`
	Host   string              `json:"host"`
	Reason ActuationSkipReason `json:"reason"`
	// ConsentRequestID names the request a consent skip waits on.
	ConsentRequestID string `json:"consent_request_id,omitempty"`
}

// ActuationResult is what one Actuate call did.
type ActuationResult struct {
	TenantID    string               `json:"tenant_id"`
	Spec        string               `json:"spec"`
	Generation  uint64               `json:"generation"`
	Disposition PlacementDisposition `json:"disposition"`
	Records     []*ActuationRecord   `json:"records"`
	Skipped     []ActuationSkip      `json:"skipped"`
}

// ActuatorConfig tunes an Actuator.
type ActuatorConfig struct {
	// CustodyMoves lets the actuator move custody work behind a granted
	// consent request. False (the default until the credential custody
	// seam lands) reports custody specs and moves none of their work.
	CustodyMoves bool
	// ClaimTTL is how long a move claim holds; DefaultActuationClaimTTL
	// when not positive.
	ClaimTTL time.Duration
}

// Actuator carries drift reports out. It holds no mutable state: what
// replicas share lives in the guarded store.
type Actuator struct {
	specs     PlacementStore
	consent   ConsentLedger
	ledger    ActuationLedger
	relocator Relocator
	admitter  PlacementDestinationAdmitter
	claims    *actuationClaims
	config    ActuatorConfig
}

// NewActuator returns an actuator. kv holds the move claims and must decide
// a guarded create, swap and delete. A missing collaborator returns
// ErrActuatorIncomplete; an unguarded kv *PlacementStoreUnguardedError.
func NewActuator(specs PlacementStore, consent ConsentLedger, ledger ActuationLedger, relocator Relocator,
	admitter PlacementDestinationAdmitter, kv interfaces.KVStore, config ActuatorConfig) (*Actuator, error) {
	if specs == nil || consent == nil || ledger == nil || relocator == nil || admitter == nil {
		return nil, ErrActuatorIncomplete
	}
	claims, err := newActuationClaims(kv, config.ClaimTTL)
	if err != nil {
		return nil, err
	}
	return &Actuator{specs: specs, consent: consent, ledger: ledger, relocator: relocator,
		admitter: admitter, claims: claims, config: config}, nil
}

// actuationMove is one piece of work a report asks to move.
type actuationMove struct {
	workID       string
	from         string
	destinations []string
}

// Actuate carries report out. It refuses (ErrActuationRefused) a nil
// report, one whose spec has since changed, and an unclassified or unknown
// disposition. Per-move failures do not stop the other moves: they are
// recorded where a move was ordered and returned joined with the result.
func (a *Actuator) Actuate(ctx context.Context, report *DriftReport) (*ActuationResult, error) {
	if report == nil {
		return nil, &ActuationRefusedError{Reason: "no drift report"}
	}
	spec, err := a.specs.GetPlacement(ctx, report.TenantID, report.Spec)
	if err != nil {
		return nil, fmt.Errorf("placement actuation: read spec %q in tenant %q: %w", report.Spec, report.TenantID, err)
	}
	disposition := placementDisposition(spec)
	if spec.Generation != report.Generation || spec.Role != report.Role || disposition != report.Disposition {
		return nil, &ActuationRefusedError{
			TenantID: report.TenantID, Spec: report.Spec,
			Reason: fmt.Sprintf("report is of generation %d (%s, %s); the stored spec is generation %d (%s, %s)",
				report.Generation, report.Role, report.Disposition, spec.Generation, spec.Role, disposition),
		}
	}
	result := &ActuationResult{
		TenantID: report.TenantID, Spec: report.Spec, Generation: report.Generation,
		Disposition: disposition, Records: []*ActuationRecord{}, Skipped: []ActuationSkip{},
	}
	moves, skips := movesOf(report)
	result.Skipped = append(result.Skipped, skips...)

	switch disposition {
	case PlacementAutomatic, PlacementNeedsConsent:
	case PlacementForbidden:
		for _, m := range moves {
			result.Skipped = append(result.Skipped, ActuationSkip{WorkID: m.workID, Host: m.from, Reason: ActuationSkipForbidden})
		}
		return result, nil
	default:
		return nil, &ActuationRefusedError{
			TenantID: report.TenantID, Spec: report.Spec,
			Reason: fmt.Sprintf("disposition %q permits no move", disposition),
		}
	}

	var errs []error
	for _, m := range moves {
		if err := a.actuateMove(ctx, report, disposition, m, result); err != nil {
			errs = append(errs, fmt.Errorf("placement actuation: spec %q work %q on %q: %w", report.Spec, m.workID, m.from, err))
		}
	}
	return result, errors.Join(errs...)
}

// movesOf collects one move per piece of work a report asks to relocate.
// Work two findings name (host not admitted and capability missing) moves
// once.
func movesOf(report *DriftReport) ([]actuationMove, []ActuationSkip) {
	var (
		moves []actuationMove
		skips []ActuationSkip
		seen  = map[string]bool{}
	)
	for _, f := range report.Findings {
		if f.WorkID == "" || seen[f.WorkID] {
			continue
		}
		switch f.Remedy.Action {
		case DriftRemedyRelocate:
			if f.Remedy.From == "" || len(f.Remedy.Destinations) == 0 {
				continue
			}
			seen[f.WorkID] = true
			moves = append(moves, actuationMove{
				workID: f.WorkID, from: f.Remedy.From,
				destinations: append([]string(nil), f.Remedy.Destinations...),
			})
		case DriftRemedyNoCandidate:
			seen[f.WorkID] = true
			skips = append(skips, ActuationSkip{WorkID: f.WorkID, Host: f.Remedy.From, Reason: ActuationSkipNoCandidate})
		}
	}
	return moves, skips
}

func (a *Actuator) actuateMove(ctx context.Context, report *DriftReport, disposition PlacementDisposition, m actuationMove, result *ActuationResult) error {
	skip := func(reason ActuationSkipReason, requestID string) {
		result.Skipped = append(result.Skipped, ActuationSkip{WorkID: m.workID, Host: m.from, Reason: reason, ConsentRequestID: requestID})
	}
	var requestID string
	if !disposition.PermitsSilentActuation() {
		if !a.config.CustodyMoves {
			skip(ActuationSkipCustodyUnavailable, "")
			return nil
		}
		req, err := a.consent.Raise(ctx, report.TenantID, ConsentMove{
			SpecName: report.Spec, SpecGeneration: report.Generation, Class: report.Role,
			WorkID: m.workID, SourceHost: m.from,
		})
		if err != nil {
			return fmt.Errorf("raise consent: %w", err)
		}
		switch req.State {
		case ConsentGranted:
			requestID = req.ID
		case ConsentPending:
			skip(ActuationSkipConsentPending, req.ID)
			return nil
		case ConsentRefused:
			skip(ActuationSkipConsentRefused, req.ID)
			return nil
		default:
			return &ConsentIncoherentError{TenantID: report.TenantID, RequestID: req.ID}
		}
	}

	claim, held, err := a.claims.acquire(ctx, report, m)
	if err != nil {
		return err
	}
	if !held {
		skip(ActuationSkipClaimed, requestID)
		return nil
	}

	base := ActuationRecord{
		TenantID: report.TenantID, SpecName: report.Spec, SpecGeneration: report.Generation,
		Role: report.Role, Disposition: disposition, WorkID: m.workID, From: m.from,
		ConsentRequestID: requestID,
	}
	var errs []error
	record := func(to string, outcome ActuationOutcome, detail string) {
		rec := base
		rec.To, rec.Outcome, rec.Detail = to, outcome, detail
		stored, err := a.ledger.Record(ctx, &rec)
		if err != nil {
			errs = append(errs, fmt.Errorf("record %s to %q: %w", outcome, to, err))
			return
		}
		result.Records = append(result.Records, stored)
	}

	moved := false
	for _, to := range m.destinations {
		refusal, err := a.admitter.AdmitDestination(ctx, report.TenantID, report.Role, to)
		if err != nil {
			record(to, ActuationAdmissionFailed, err.Error())
			errs = append(errs, fmt.Errorf("admission of %q: %w", to, err))
			continue
		}
		if refusal != nil {
			record(to, ActuationAdmissionRefused, refusal.String())
			continue
		}
		err = a.relocator.Relocate(ctx, PlacementRelocation{
			TenantID: report.TenantID, SpecName: report.Spec, SpecGeneration: report.Generation,
			Role: report.Role, WorkID: m.workID, From: m.from, To: to, ConsentRequestID: requestID,
		})
		if err != nil {
			record(to, ActuationRelocateFailed, err.Error())
			errs = append(errs, fmt.Errorf("relocate to %q: %w", to, err))
		} else {
			record(to, ActuationRelocated, "")
			moved = true
		}
		// One ordered move per piece of work per sweep: a failed relocate
		// is retried by the next sweep, not fanned out to every host.
		break
	}
	if !moved {
		if allRefusedOrFailed(result.Records, m.workID) {
			skip(ActuationSkipNoDestination, requestID)
		}
		// Release the claim so the next sweep may retry at once; a moved
		// piece of work keeps it until it expires.
		if err := a.claims.release(ctx, claim); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// allRefusedOrFailed reports whether no record of workID is an ordered move
// (relocated or relocate_failed): every destination was turned away.
func allRefusedOrFailed(records []*ActuationRecord, workID string) bool {
	for _, r := range records {
		if r.WorkID == workID && (r.Outcome == ActuationRelocated || r.Outcome == ActuationRelocateFailed) {
			return false
		}
	}
	return true
}

// actuationClaims guards a move against a second replica ordering it.
type actuationClaims struct {
	kv      interfaces.KVStore
	creator guardedCreator
	swapper guardedSwapper
	deleter guardedDeleter
	ttl     time.Duration
	now     func() time.Time
}

type actuationClaim struct {
	key  string
	data []byte
}

type storedActuationClaim struct {
	Token     string    `json:"token"`
	ClaimedAt time.Time `json:"claimed_at"`
}

func newActuationClaims(kv interfaces.KVStore, ttl time.Duration) (*actuationClaims, error) {
	if kv == nil {
		return nil, &PlacementStoreUnguardedError{Missing: "a store"}
	}
	creator, ok := kv.(guardedCreator)
	if !ok {
		return nil, &PlacementStoreUnguardedError{Missing: "PutIfAbsent"}
	}
	swapper, ok := kv.(guardedSwapper)
	if !ok {
		return nil, &PlacementStoreUnguardedError{Missing: "CompareAndSwap"}
	}
	deleter, ok := kv.(guardedDeleter)
	if !ok {
		return nil, &PlacementStoreUnguardedError{Missing: "CompareAndDelete"}
	}
	if ttl <= 0 {
		ttl = DefaultActuationClaimTTL
	}
	return &actuationClaims{kv: kv, creator: creator, swapper: swapper, deleter: deleter, ttl: ttl,
		now: func() time.Time { return time.Now().UTC() }}, nil
}

func actuationClaimID(report *DriftReport, m actuationMove) string {
	h := sha256.New()
	for _, field := range []string{
		actuationClaimDomain, report.TenantID, report.Spec, strconv.FormatUint(report.Generation, 10), m.workID, m.from,
	} {
		writeConsentField(h, field)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// acquire claims the move. It returns held false when another replica's
// live claim holds it, and an error when the store cannot answer: an
// unreadable claim is never taken as free.
func (c *actuationClaims) acquire(ctx context.Context, report *DriftReport, m actuationMove) (*actuationClaim, bool, error) {
	id := actuationClaimID(report, m)
	key, err := entityKey(actuationClaimKeyspace, report.TenantID, "id", id)
	if err != nil {
		return nil, false, err
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, false, fmt.Errorf("move claim %q: token: %w", id, err)
	}
	now := c.now()
	data, err := json.Marshal(storedActuationClaim{Token: hex.EncodeToString(token[:]), ClaimedAt: now})
	if err != nil {
		return nil, false, fmt.Errorf("move claim %q: encode: %w", id, err)
	}
	created, err := c.creator.PutIfAbsent(ctx, key, data)
	if err != nil {
		return nil, false, fmt.Errorf("move claim %q: create: %w", id, err)
	}
	if created {
		return &actuationClaim{key: key, data: data}, true, nil
	}
	raw, err := c.kv.Get(ctx, key)
	if err != nil {
		if qerrors.IsNotFound(err) {
			// Released between the create and the read: the next sweep
			// claims it.
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("move claim %q: read: %w", id, err)
	}
	var held storedActuationClaim
	if err := json.Unmarshal(raw, &held); err != nil {
		return nil, false, fmt.Errorf("move claim %q: decode: %w", id, err)
	}
	if now.Sub(held.ClaimedAt) < c.ttl {
		return nil, false, nil
	}
	swapped, err := c.swapper.CompareAndSwap(ctx, key, raw, data)
	if err != nil {
		return nil, false, fmt.Errorf("move claim %q: take over: %w", id, err)
	}
	if !swapped {
		return nil, false, nil
	}
	return &actuationClaim{key: key, data: data}, true, nil
}

// release drops the claim if it is still this actuator's.
func (c *actuationClaims) release(ctx context.Context, claim *actuationClaim) error {
	if _, err := c.deleter.CompareAndDelete(ctx, claim.key, claim.data); err != nil {
		return fmt.Errorf("move claim %q: release: %w", claim.key, err)
	}
	return nil
}

// PlacementReconciler is the server-side sweep: for every spec of a tenant
// that may actuate, it reports drift and carries the report out. It has no
// verb of its own.
type PlacementReconciler struct {
	specs    PlacementStore
	reporter *DriftReporter
	actuator *Actuator
}

// NewPlacementReconciler returns a reconciler, or ErrPlacementReconcilerNil.
func NewPlacementReconciler(specs PlacementStore, reporter *DriftReporter, actuator *Actuator) (*PlacementReconciler, error) {
	if specs == nil || reporter == nil || actuator == nil {
		return nil, ErrPlacementReconcilerNil
	}
	return &PlacementReconciler{specs: specs, reporter: reporter, actuator: actuator}, nil
}

// Sweep reconciles the tenant's specs whose actuate is true, in name order.
// A spec that fails does not stop the others; the failures are returned
// joined, each naming its spec.
func (r *PlacementReconciler) Sweep(ctx context.Context, tenantID string) ([]*ActuationResult, error) {
	specs, err := r.specs.ListPlacements(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("placement reconcile: list specs of tenant %q: %w", tenantID, err)
	}
	var (
		results []*ActuationResult
		errs    []error
	)
	for _, spec := range specs {
		if spec == nil || !spec.Actuate {
			continue
		}
		report, err := r.reporter.ReportDrift(ctx, tenantID, spec.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("placement reconcile: drift of spec %q in tenant %q: %w", spec.Name, tenantID, err))
			continue
		}
		result, err := r.actuator.Actuate(ctx, report)
		if result != nil {
			results = append(results, result)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("placement reconcile: tenant %q: %w", tenantID, err))
		}
	}
	return results, errors.Join(errs...)
}

// ActuationInvalidError refuses a record or filter that cannot be used.
type ActuationInvalidError struct {
	Field  string
	Reason string
}

func (e *ActuationInvalidError) Error() string {
	return fmt.Sprintf("placement actuation: %s %s", e.Field, e.Reason)
}

// Unwrap returns ErrActuationInvalid.
func (e *ActuationInvalidError) Unwrap() error { return ErrActuationInvalid }

// ActuationIncoherentError refuses a stored record that does not describe
// its own key.
type ActuationIncoherentError struct {
	TenantID string
	ID       string
}

func (e *ActuationIncoherentError) Error() string {
	return fmt.Sprintf("placement actuation record %q in tenant %q does not match its id", e.ID, e.TenantID)
}

// Unwrap returns ErrActuationIncoherent.
func (e *ActuationIncoherentError) Unwrap() error { return ErrActuationIncoherent }

// ActuationRefusedError refuses to carry a report out.
type ActuationRefusedError struct {
	TenantID string
	Spec     string
	Reason   string
}

func (e *ActuationRefusedError) Error() string {
	if e.Spec == "" {
		return "placement actuation refused: " + e.Reason
	}
	return fmt.Sprintf("placement actuation of spec %q in tenant %q refused: %s", e.Spec, e.TenantID, e.Reason)
}

// Unwrap returns ErrActuationRefused.
func (e *ActuationRefusedError) Unwrap() error { return ErrActuationRefused }
