// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// actuationKeyspace holds the tenant-scoped actuation records, a sibling of
// the consent requests.
const actuationKeyspace = "orch/placement-actuation/"

// actuationIDDomain separates actuation record ids from every other hash.
const actuationIDDomain = "quicbaas/placement-actuation/v1"

// ActuationOutcome is what became of one move the actuator decided on.
type ActuationOutcome string

// The closed set of actuation outcomes.
const (
	// ActuationMoved: the Relocator carried the move out.
	ActuationMoved ActuationOutcome = "moved"
	// ActuationFailed: the Relocator was called and returned an error.
	ActuationFailed ActuationOutcome = "failed"
	// ActuationAdmissionRefused: no destination was admitted, so nothing
	// was moved. A refusal is recorded, never overridden.
	ActuationAdmissionRefused ActuationOutcome = "admission_refused"
	// ActuationAwaitingConsent: the move needs a person's word and its
	// request is pending.
	ActuationAwaitingConsent ActuationOutcome = "awaiting_consent"
	// ActuationConsentRefused: a person refused the move.
	ActuationConsentRefused ActuationOutcome = "consent_refused"
	// ActuationCustodyUnavailable: the move needs consent, and this
	// actuator does not carry consented moves out (the custody seam has not
	// landed), so no request is raised and nothing is moved.
	ActuationCustodyUnavailable ActuationOutcome = "custody_unavailable"
)

func (o ActuationOutcome) known() bool {
	switch o {
	case ActuationMoved, ActuationFailed, ActuationAdmissionRefused, ActuationAwaitingConsent,
		ActuationConsentRefused, ActuationCustodyUnavailable:
		return true
	}
	return false
}

// PlacementMove is one move the actuator orders: one piece of work leaving
// its source host for an admitted destination.
type PlacementMove struct {
	TenantID        string `json:"tenant_id"`
	SpecName        string `json:"spec_name"`
	SpecGeneration  uint64 `json:"spec_generation"`
	Role            string `json:"role"`
	WorkID          string `json:"work_id"`
	SourceHost      string `json:"source_host"`
	DestinationHost string `json:"destination_host"`
}

// Relocator carries a move out. It only moves: it decides nothing and
// writes no record; the actuator, which decides, records the outcome.
// The orchestration service implements it as a re-spawn with strict host
// affinity to the destination.
type Relocator interface {
	Relocate(ctx context.Context, move PlacementMove) error
}

// PlacementDestinationAdmission asks capacity admission whether a host may
// take one more piece of a role's work now. It returns nil when the host is
// admitted and the refusal otherwise; an error means the question could not
// be answered and fails the actuation. The server implements it over
// FleetAdmission.Admit and the fleet registry's records for the host.
type PlacementDestinationAdmission interface {
	AdmitDestination(ctx context.Context, tenantID, host, role string) (*FleetNodeRefusal, error)
}

// ActuationRecord is the actuator's record of one move it decided on,
// whatever became of it.
type ActuationRecord struct {
	// ID is derived from the move and its outcome (actuationRecordID): a
	// move that failed and then succeeded leaves two records, while repeats
	// of one result collapse onto one.
	ID       string `json:"id"`
	TenantID string `json:"tenant_id"`
	// SpecName, SpecGeneration and Role name the spec the move serves.
	SpecName       string               `json:"spec_name"`
	SpecGeneration uint64               `json:"spec_generation"`
	Role           string               `json:"role"`
	Disposition    PlacementDisposition `json:"disposition"`
	WorkID         string               `json:"work_id"`
	SourceHost     string               `json:"source_host"`
	// DestinationHost is the admitted destination; empty when no
	// destination was chosen.
	DestinationHost string           `json:"destination_host,omitempty"`
	Outcome         ActuationOutcome `json:"outcome"`
	// ConsentRequestID is the consent request the move waited on or was
	// carried out under, for a consented move.
	ConsentRequestID string `json:"consent_request_id,omitempty"`
	// Detail says why: the relocation error, the admission refusals.
	Detail     string    `json:"detail,omitempty"`
	RecordedAt time.Time `json:"recorded_at"`
}

// actuationRecordID returns the hex SHA-256 of the record's move and
// outcome, each field length-prefixed so distinct records cannot collide.
func actuationRecordID(r *ActuationRecord) string {
	h := sha256.New()
	for _, field := range []string{
		actuationIDDomain, r.TenantID, r.SpecName, strconv.FormatUint(r.SpecGeneration, 10),
		r.WorkID, r.SourceHost, r.DestinationHost, string(r.Outcome),
	} {
		writeConsentField(h, field)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ActuationFilter narrows ListActuations. Every set field must match.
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
	// Record stores r under its derived id and returns the stored record.
	// A record already stored under that id is returned as stored (a
	// repeat of one result collapses), never overwritten.
	Record(ctx context.Context, r *ActuationRecord) (*ActuationRecord, error)
	// List returns the tenant's records that match filter, ordered by
	// RecordedAt then id. A stored record that does not decode fails the
	// list.
	List(ctx context.Context, tenantID string, filter *ActuationFilter) ([]*ActuationRecord, error)
}

type actuationLedger struct {
	kv      interfaces.KVStore
	creator guardedCreator
	now     func() time.Time
}

// NewActuationLedger returns the ledger over kv, which must offer the
// guarded create.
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

func (l *actuationLedger) Record(ctx context.Context, r *ActuationRecord) (*ActuationRecord, error) {
	if r == nil {
		return nil, &ActuationInvalidError{Field: "record", Reason: "is nil"}
	}
	for _, f := range []struct{ name, value string }{
		{"tenant_id", r.TenantID}, {"spec_name", r.SpecName}, {"work_id", r.WorkID}, {"source_host", r.SourceHost},
	} {
		if f.value == "" {
			return nil, &ActuationInvalidError{Field: f.name, Reason: "is empty"}
		}
	}
	if !r.Outcome.known() {
		return nil, &ActuationInvalidError{Field: "outcome", Reason: fmt.Sprintf("is %q", r.Outcome)}
	}
	next := *r
	next.ID = actuationRecordID(&next)
	if next.RecordedAt.IsZero() {
		next.RecordedAt = l.now()
	}
	key, err := entityKey(actuationKeyspace, next.TenantID, "id", next.ID)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(&next)
	if err != nil {
		return nil, fmt.Errorf("placement actuation %q: encode: %w", next.ID, err)
	}
	stored, err := l.creator.PutIfAbsent(ctx, key, data)
	if err != nil {
		return nil, fmt.Errorf("placement actuation %q: create: %w", next.ID, err)
	}
	if stored {
		return &next, nil
	}
	raw, err := l.kv.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("placement actuation %q: read: %w", next.ID, err)
	}
	return decodeActuation(next.TenantID, next.ID, raw)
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
		record, err := decodeActuation(tenantID, idFromKey(key, prefix), value)
		if err != nil {
			return err
		}
		if filter.matches(record) {
			records = append(records, record)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool {
		if !records[i].RecordedAt.Equal(records[j].RecordedAt) {
			return records[i].RecordedAt.Before(records[j].RecordedAt)
		}
		return records[i].ID < records[j].ID
	})
	return records, nil
}

// decodeActuation decodes a stored record and refuses one that does not
// describe its own key.
func decodeActuation(tenantID, id string, raw []byte) (*ActuationRecord, error) {
	var record ActuationRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, fmt.Errorf("placement actuation %q: decode: %w", id, err)
	}
	if record.TenantID != tenantID || record.ID != id || actuationRecordID(&record) != id {
		return nil, &ActuationInvalidError{Field: "stored record " + id, Reason: "does not describe its own key"}
	}
	return &record, nil
}

// --- Actuator ---------------------------------------------------------------

// Actuator carries a drift report out. It consumes the report; it never
// re-derives one. Each relocate finding that names a piece of work becomes
// at most one move, and every move it decides on is recorded, failures and
// refusals included.
//
//   - forbidden (actuate false): nothing is done and nothing is recorded.
//   - unclassified, or a disposition it does not know: the actuation is
//     refused with *PlacementActuationRefusedError, before anything moves.
//   - automatic (fungible roles): the first destination admission admits
//     is ordered through the Relocator.
//   - needs_consent: refused as custody_unavailable unless the actuator was
//     built WithConsentedMoves; then a consent request is raised and the
//     Relocator is called only once that request is granted.
//
// An unreadable consent ledger, a failed admission question or a record that
// cannot be written fails the actuation: it never defaults to a move.
type Actuator struct {
	relocator Relocator
	admission PlacementDestinationAdmission
	records   ActuationLedger
	consent   ConsentLedger
	consented bool
}

// ActuatorOption configures an Actuator.
type ActuatorOption func(*Actuator)

// WithConsentedMoves lets the actuator carry out needs_consent moves behind
// a granted request in consent. Without it a needs_consent move is recorded
// as custody_unavailable: until the custody seam lands, only fungible roles
// are moved (placement design, Credential custody).
func WithConsentedMoves(consent ConsentLedger) ActuatorOption {
	return func(a *Actuator) {
		a.consent = consent
		a.consented = true
	}
}

// ErrActuatorIncomplete refuses an actuator missing a port.
var ErrActuatorIncomplete = errors.New("placement: actuator needs a relocator, a destination admission and an actuation ledger")

// NewActuator returns the actuator over its ports.
func NewActuator(relocator Relocator, admission PlacementDestinationAdmission, records ActuationLedger, opts ...ActuatorOption) (*Actuator, error) {
	if relocator == nil || admission == nil || records == nil {
		return nil, ErrActuatorIncomplete
	}
	a := &Actuator{relocator: relocator, admission: admission, records: records}
	for _, opt := range opts {
		opt(a)
	}
	if a.consented && a.consent == nil {
		return nil, fmt.Errorf("%w: consented moves need a consent ledger", ErrActuatorIncomplete)
	}
	return a, nil
}

// Actuate carries report out and returns the records it wrote, in finding
// order.
func (a *Actuator) Actuate(ctx context.Context, report *DriftReport) ([]*ActuationRecord, error) {
	if report == nil {
		return nil, &PlacementActuationRefusedError{Reason: "no drift report"}
	}
	switch report.Disposition {
	case PlacementForbidden:
		return nil, nil
	case PlacementAutomatic, PlacementNeedsConsent:
	default:
		return nil, &PlacementActuationRefusedError{
			TenantID: report.TenantID, Spec: report.Spec, Disposition: report.Disposition,
			Reason: "the spec's role has no actuation class",
		}
	}
	var records []*ActuationRecord
	for _, finding := range report.Findings {
		if finding.Remedy.Action != DriftRemedyRelocate || finding.WorkID == "" {
			continue
		}
		record, err := a.actuateOne(ctx, report, finding)
		if err != nil {
			return records, err
		}
		stored, err := a.records.Record(ctx, record)
		if err != nil {
			return records, err
		}
		records = append(records, stored)
	}
	return records, nil
}

// actuateOne decides one move and carries it out, returning the record to
// write. An error is a question that could not be answered.
func (a *Actuator) actuateOne(ctx context.Context, report *DriftReport, finding DriftFinding) (*ActuationRecord, error) {
	source := finding.Remedy.From
	if source == "" {
		source = finding.Host
	}
	record := &ActuationRecord{
		TenantID: report.TenantID, SpecName: report.Spec, SpecGeneration: report.Generation,
		Role: report.Role, Disposition: report.Disposition, WorkID: finding.WorkID, SourceHost: source,
	}
	if report.Disposition == PlacementNeedsConsent {
		if !a.consented {
			record.Outcome = ActuationCustodyUnavailable
			record.Detail = "the role holds custody; consented moves are not carried out until the custody seam lands"
			return record, nil
		}
		move := ConsentMove{
			SpecName: report.Spec, SpecGeneration: report.Generation, Class: report.Role,
			WorkID: finding.WorkID, SourceHost: source,
		}
		request, err := a.consent.Raise(ctx, report.TenantID, move)
		if err != nil {
			return nil, err
		}
		record.ConsentRequestID = request.ID
		switch request.State {
		case ConsentGranted:
		case ConsentPending:
			record.Outcome = ActuationAwaitingConsent
			return record, nil
		case ConsentRefused:
			record.Outcome = ActuationConsentRefused
			record.Detail = request.Reason
			return record, nil
		default:
			return nil, &ConsentIncoherentError{TenantID: report.TenantID, RequestID: request.ID}
		}
	}
	var refusals []string
	for _, destination := range finding.Remedy.Destinations {
		if destination == source {
			continue
		}
		refusal, err := a.admission.AdmitDestination(ctx, report.TenantID, destination, report.Role)
		if err != nil {
			return nil, fmt.Errorf("placement actuation: admission of %q: %w", destination, err)
		}
		if refusal != nil {
			refusals = append(refusals, destination+": "+refusal.String())
			continue
		}
		record.DestinationHost = destination
		move := PlacementMove{
			TenantID: report.TenantID, SpecName: report.Spec, SpecGeneration: report.Generation,
			Role: report.Role, WorkID: finding.WorkID, SourceHost: source, DestinationHost: destination,
		}
		if err := a.relocator.Relocate(ctx, move); err != nil {
			record.Outcome = ActuationFailed
			record.Detail = err.Error()
			return record, nil
		}
		record.Outcome = ActuationMoved
		return record, nil
	}
	record.Outcome = ActuationAdmissionRefused
	if len(refusals) == 0 {
		record.Detail = "no destination other than the source"
	} else {
		record.Detail = strings.Join(refusals, "; ")
	}
	return record, nil
}

// --- Errors -----------------------------------------------------------------

var (
	// ErrActuationInvalid refuses an actuation record or filter.
	ErrActuationInvalid = errors.New("placement: invalid actuation record")
	// ErrPlacementActuationRefused refuses to actuate a report.
	ErrPlacementActuationRefused = errors.New("placement: actuation refused")
)

// ActuationInvalidError names the field of a record or filter that is wrong.
type ActuationInvalidError struct {
	Field  string
	Reason string
}

func (e *ActuationInvalidError) Error() string {
	return fmt.Sprintf("placement actuation: %s %s", e.Field, e.Reason)
}
func (e *ActuationInvalidError) Unwrap() error { return ErrActuationInvalid }

// PlacementActuationRefusedError: the actuator refused a report as a whole.
type PlacementActuationRefusedError struct {
	TenantID    string
	Spec        string
	Disposition PlacementDisposition
	Reason      string
}

func (e *PlacementActuationRefusedError) Error() string {
	return fmt.Sprintf("placement: actuation of spec %q in tenant %q refused (disposition %q): %s", e.Spec, e.TenantID, e.Disposition, e.Reason)
}
func (e *PlacementActuationRefusedError) Unwrap() error { return ErrPlacementActuationRefused }
