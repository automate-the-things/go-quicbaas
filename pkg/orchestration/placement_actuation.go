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
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// The actuator carries a drift report out. It consumes the report; it never
// re-derives one. It decides and the Relocator only moves, so the actuator
// writes the ActuationRecord of every move it orders, failures included, and
// of every destination admission refused. Three rules keep it from moving
// what it must not:
//
//   - The spec's disposition decides: forbidden moves nothing, unclassified
//     (or any value outside the closed set) refuses, needs_consent moves only
//     behind a granted request, and only when custody moves are enabled.
//   - Before it orders a move it asks admission about the destination. A
//     refusal is recorded and the next destination is tried; it is never
//     overridden.
//   - A failed read (the spec, the consent ledger, admission, the actuation
//     ledger) fails the actuation. None defaults to permission.

// actuationKeyspace holds the tenant-scoped actuation records, a sibling of
// the spec and consent keyspaces.
const actuationKeyspace = "orch/placement-actuation/"

// actuationIDDomain separates the record-id hash from any other hash over the
// same fields.
const actuationIDDomain = "quicbaas/placement-actuation/v1"

// ActuationOutcome is what became of one move the actuator considered.
type ActuationOutcome string

const (
	// ActuationMoved: admission admitted the destination and the Relocator
	// moved the work there.
	ActuationMoved ActuationOutcome = "moved"
	// ActuationFailed: admission admitted the destination but the Relocator
	// failed. Detail carries its error.
	ActuationFailed ActuationOutcome = "failed"
	// ActuationAdmissionRefused: admission refused the destination; nothing
	// was moved there. Detail carries the refusal.
	ActuationAdmissionRefused ActuationOutcome = "admission_refused"
	// ActuationCustodyUnavailable: the work holds custody and the actuator
	// is not enabled for custody moves (placement design, credential
	// custody): it is reported, never moved, and no consent is raised.
	ActuationCustodyUnavailable ActuationOutcome = "custody_unavailable"
)

func (o ActuationOutcome) known() bool {
	switch o {
	case ActuationMoved, ActuationFailed, ActuationAdmissionRefused, ActuationCustodyUnavailable:
		return true
	}
	return false
}

// Errors the actuator and its ledger return, matched with errors.Is.
var (
	ErrActuationInvalid    = errors.New("placement actuation: invalid record or input")
	ErrActuationRefused    = errors.New("placement actuation: refused")
	ErrActuationIncoherent = errors.New("placement actuation: stored record does not match its id")
	ErrActuatorIncomplete  = errors.New("placement actuation: actuator needs specs, a consent ledger, an actuation ledger, admission and a relocator")
)

// ActuationRecord is the actuator's record of one decision it carried out.
// Its id hashes the move and its outcome, so a move that failed and then
// succeeded leaves two records while repeats of one result collapse into one.
type ActuationRecord struct {
	ID             string               `json:"id"`
	TenantID       string               `json:"tenant_id"`
	Spec           string               `json:"spec"`
	SpecGeneration uint64               `json:"spec_generation"`
	Role           string               `json:"role"`
	Disposition    PlacementDisposition `json:"disposition"`
	WorkID         string               `json:"work_id"`
	From           string               `json:"from"`
	// To is the destination; empty only for custody_unavailable.
	To      string           `json:"to,omitempty"`
	Outcome ActuationOutcome `json:"outcome"`
	// Detail is the refusal or the failure, as text. It is not part of the
	// id: a repeat of one failure with a different message is one record.
	Detail string `json:"detail,omitempty"`
	// ConsentRequestID names the granted request a consented move ran
	// behind.
	ConsentRequestID string    `json:"consent_request_id,omitempty"`
	RecordedAt       time.Time `json:"recorded_at"`
}

// recordID returns the hex SHA-256 of the record's tenant, spec, generation,
// role, work, source, destination and outcome, each length-prefixed.
func (r *ActuationRecord) recordID() string {
	h := sha256.New()
	for _, field := range []string{
		actuationIDDomain, r.TenantID, r.Spec, strconv.FormatUint(r.SpecGeneration, 10),
		r.Role, r.WorkID, r.From, r.To, string(r.Outcome),
	} {
		writeConsentField(h, field)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (r *ActuationRecord) validate() error {
	if !r.Outcome.known() {
		return &ActuationInvalidError{Field: "outcome", Reason: fmt.Sprintf("is %q", r.Outcome)}
	}
	for _, f := range []struct{ name, value string }{
		{"tenant_id", r.TenantID}, {"spec", r.Spec}, {"role", r.Role}, {"work_id", r.WorkID}, {"from", r.From},
	} {
		if f.value == "" {
			return &ActuationInvalidError{Field: f.name, Reason: "is empty"}
		}
	}
	if r.SpecGeneration == 0 {
		return &ActuationInvalidError{Field: "spec_generation", Reason: "is zero; a stored spec has a generation"}
	}
	if r.To == "" && r.Outcome != ActuationCustodyUnavailable {
		return &ActuationInvalidError{Field: "to", Reason: "is empty; only custody_unavailable names no destination"}
	}
	return nil
}

// ActuationFilter narrows ListActuations. Empty fields match everything.
type ActuationFilter struct {
	Spec    string           `json:"spec,omitempty"`
	WorkID  string           `json:"work_id,omitempty"`
	Outcome ActuationOutcome `json:"outcome,omitempty"`
}

// ActuationLedger stores actuation records per tenant. Records are never
// rewritten or deleted.
type ActuationLedger interface {
	// Record stores rec under its derived id and returns what is stored: rec,
	// or the record a repeat of the same result stored first. An invalid
	// record returns *ActuationInvalidError.
	Record(ctx context.Context, rec *ActuationRecord) (*ActuationRecord, error)

	// List returns the tenant's records that match filter, ordered by
	// RecordedAt then id. A stored record that does not decode or does not
	// match its key fails the list.
	List(ctx context.Context, tenantID string, filter *ActuationFilter) ([]*ActuationRecord, error)
}

type actuationLedger struct {
	kv      interfaces.KVStore
	creator guardedCreator
	now     func() time.Time
}

// NewActuationLedger returns an ActuationLedger over kv, which must offer
// PutIfAbsent so two replicas recording one result store one record. A nil
// kv or one without PutIfAbsent returns *PlacementStoreUnguardedError.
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
		return nil, &ActuationInvalidError{Field: "record", Reason: "is nil"}
	}
	if err := rec.validate(); err != nil {
		return nil, err
	}
	stored := *rec
	stored.ID = stored.recordID()
	if stored.RecordedAt.IsZero() {
		stored.RecordedAt = l.now()
	}
	key, err := entityKey(actuationKeyspace, stored.TenantID, "record_id", stored.ID)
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
	if filter == nil {
		filter = &ActuationFilter{}
	}
	if filter.Outcome != "" && !filter.Outcome.known() {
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
		if (filter.Spec == "" || rec.Spec == filter.Spec) &&
			(filter.WorkID == "" || rec.WorkID == filter.WorkID) &&
			(filter.Outcome == "" || rec.Outcome == filter.Outcome) {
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

// decodeActuation decodes a record read from recordID's key in tenantID and
// refuses one that does not describe that key.
func decodeActuation(tenantID, recordID string, raw []byte) (*ActuationRecord, error) {
	var rec ActuationRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("placement actuation %q: decode: %w", recordID, err)
	}
	if rec.TenantID != tenantID || rec.ID != recordID || rec.recordID() != recordID || rec.validate() != nil {
		return nil, &ActuationIncoherentError{TenantID: tenantID, RecordID: recordID}
	}
	return &rec, nil
}

// PlacementAdmission answers whether host may take one more piece of role's
// work for tenantID now. A nil refusal with a nil error admits; an error
// means the answer is unknown, and the actuator moves nothing on it.
type PlacementAdmission interface {
	AdmitPlacement(ctx context.Context, tenantID, role, host string) (*FleetNodeRefusal, error)
}

// RelocationOrder is one move the actuator orders.
type RelocationOrder struct {
	TenantID       string
	Spec           string
	SpecGeneration uint64
	Role           string
	WorkID         string
	From           string
	To             string
}

// Relocator carries one move out. It only moves: the actuator, which
// decided, records the result.
type Relocator interface {
	Relocate(ctx context.Context, order RelocationOrder) error
}

// ActuatorConfig is what an Actuator is built from.
type ActuatorConfig struct {
	Specs     PlacementStore
	Consent   ConsentLedger
	Ledger    ActuationLedger
	Admission PlacementAdmission
	Relocator Relocator
	// CustodyMoves enables needs_consent moves behind a granted request.
	// It stays false until the custody seam lands (placement design,
	// credential custody): custody work is then recorded as
	// custody_unavailable and never moved.
	CustodyMoves bool
}

// Actuator carries drift reports out.
type Actuator struct {
	cfg ActuatorConfig
}

// NewActuator returns an Actuator, or ErrActuatorIncomplete when a port is
// missing.
func NewActuator(cfg ActuatorConfig) (*Actuator, error) {
	if cfg.Specs == nil || cfg.Consent == nil || cfg.Ledger == nil || cfg.Admission == nil || cfg.Relocator == nil {
		return nil, ErrActuatorIncomplete
	}
	return &Actuator{cfg: cfg}, nil
}

// ActuationResult is what one Actuate call did.
type ActuationResult struct {
	TenantID    string               `json:"tenant_id"`
	Spec        string               `json:"spec"`
	Generation  uint64               `json:"generation"`
	Disposition PlacementDisposition `json:"disposition"`
	// Records are the actuation records this call stored (or found stored
	// for a repeated result), in the order the moves were considered.
	Records []*ActuationRecord `json:"records"`
	// Consents are the consent requests a consented move waits on: raised
	// by this call or already stored, pending or refused.
	Consents []*PlacementConsentRequest `json:"consents,omitempty"`
}

// placementMove is one work item a report says to relocate.
type placementMove struct {
	workID       string
	from         string
	destinations []string
}

// relocationMoves collects one move per work id from the report's relocate
// remedies, in report order. A work item with several findings (a host not
// admitted that also lacks a capability) is moved once.
func relocationMoves(report *DriftReport) []placementMove {
	var moves []placementMove
	seen := map[string]bool{}
	for _, f := range report.Findings {
		if f.Remedy.Action != DriftRemedyRelocate || f.WorkID == "" || seen[f.WorkID] {
			continue
		}
		seen[f.WorkID] = true
		moves = append(moves, placementMove{
			workID: f.WorkID, from: f.Remedy.From, destinations: append([]string(nil), f.Remedy.Destinations...),
		})
	}
	return moves
}

// Actuate carries report out. A forbidden disposition moves nothing and is
// not an error. An unclassified or unknown disposition, a report whose spec
// is no longer stored at its generation or no longer actuated, and any
// failed read refuse with an error.
func (a *Actuator) Actuate(ctx context.Context, report *DriftReport) (*ActuationResult, error) {
	if report == nil || report.TenantID == "" || report.Spec == "" || report.Generation == 0 {
		return nil, &ActuationInvalidError{Field: "report", Reason: "does not name its tenant, spec and generation"}
	}
	result := &ActuationResult{
		TenantID: report.TenantID, Spec: report.Spec, Generation: report.Generation,
		Disposition: report.Disposition, Records: []*ActuationRecord{},
	}
	switch report.Disposition {
	case PlacementForbidden:
		return result, nil
	case PlacementAutomatic, PlacementNeedsConsent:
	default:
		return nil, &ActuationRefusedError{TenantID: report.TenantID, Spec: report.Spec, Reason: fmt.Sprintf("disposition %q is not actuated", report.Disposition)}
	}
	// The report is a snapshot: act only while the spec still says what it
	// said, at the same generation, with actuate on.
	spec, err := a.cfg.Specs.GetPlacement(ctx, report.TenantID, report.Spec)
	if err != nil {
		return nil, fmt.Errorf("placement actuation %q: read spec: %w", report.Spec, err)
	}
	if spec.Generation != report.Generation {
		return nil, &PlacementSpecStaleError{TenantID: report.TenantID, Name: report.Spec, Read: report.Generation, Current: spec.Generation}
	}
	if placementDisposition(spec) != report.Disposition {
		return nil, &ActuationRefusedError{TenantID: report.TenantID, Spec: report.Spec, Reason: fmt.Sprintf("disposition is now %q", placementDisposition(spec))}
	}

	for _, move := range relocationMoves(report) {
		base := ActuationRecord{
			TenantID: report.TenantID, Spec: report.Spec, SpecGeneration: report.Generation,
			Role: report.Role, Disposition: report.Disposition, WorkID: move.workID, From: move.from,
		}
		if report.Disposition == PlacementNeedsConsent {
			if !a.cfg.CustodyMoves {
				rec := base
				rec.Outcome = ActuationCustodyUnavailable
				rec.Detail = "custody moves are not enabled; the work is reported, not moved"
				if err := a.record(ctx, result, &rec); err != nil {
					return nil, err
				}
				continue
			}
			consentMove := ConsentMove{
				SpecName: report.Spec, SpecGeneration: report.Generation, Class: report.Role,
				WorkID: move.workID, SourceHost: move.from,
			}
			granted, err := a.cfg.Consent.Granted(ctx, report.TenantID, consentMove)
			if err != nil {
				return nil, fmt.Errorf("placement actuation %q: consent for work %q: %w", report.Spec, move.workID, err)
			}
			if !granted {
				req, err := a.cfg.Consent.Raise(ctx, report.TenantID, consentMove)
				if err != nil {
					return nil, fmt.Errorf("placement actuation %q: raise consent for work %q: %w", report.Spec, move.workID, err)
				}
				result.Consents = append(result.Consents, req)
				continue
			}
			base.ConsentRequestID = consentMove.RequestID(report.TenantID)
		}
		if err := a.relocate(ctx, result, base, move.destinations); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// relocate asks admission about each destination in order, records every
// refusal, and orders the move to the first admitted one. It orders at most
// one move per work item per call.
func (a *Actuator) relocate(ctx context.Context, result *ActuationResult, base ActuationRecord, destinations []string) error {
	for _, dest := range destinations {
		refusal, err := a.cfg.Admission.AdmitPlacement(ctx, base.TenantID, base.Role, dest)
		if err != nil {
			return fmt.Errorf("placement actuation %q: admission for work %q on host %q: %w", base.Spec, base.WorkID, dest, err)
		}
		rec := base
		rec.To = dest
		if refusal != nil {
			rec.Outcome = ActuationAdmissionRefused
			rec.Detail = refusal.String()
			if err := a.record(ctx, result, &rec); err != nil {
				return err
			}
			continue
		}
		moveErr := a.cfg.Relocator.Relocate(ctx, RelocationOrder{
			TenantID: base.TenantID, Spec: base.Spec, SpecGeneration: base.SpecGeneration,
			Role: base.Role, WorkID: base.WorkID, From: base.From, To: dest,
		})
		rec.Outcome = ActuationMoved
		if moveErr != nil {
			rec.Outcome = ActuationFailed
			rec.Detail = moveErr.Error()
		}
		return a.record(ctx, result, &rec)
	}
	return nil
}

func (a *Actuator) record(ctx context.Context, result *ActuationResult, rec *ActuationRecord) error {
	stored, err := a.cfg.Ledger.Record(ctx, rec)
	if err != nil {
		return fmt.Errorf("placement actuation %q: record %s of work %q: %w", rec.Spec, rec.Outcome, rec.WorkID, err)
	}
	result.Records = append(result.Records, stored)
	return nil
}

// placementDriftReporter is the part of DriftReporter the reconciler uses.
type placementDriftReporter interface {
	ReportDrift(ctx context.Context, tenantID, name string) (*DriftReport, error)
}

// PlacementReconciler sweeps a tenant's actuated specs: it reports each one's
// drift and hands the report to the actuator. It is the server-side loop
// behind the actuator; it has no verb.
type PlacementReconciler struct {
	specs    PlacementStore
	reporter placementDriftReporter
	actuator *Actuator
}

// ErrPlacementReconcilerIncomplete refuses a reconciler without its parts.
var ErrPlacementReconcilerIncomplete = errors.New("placement reconciler: needs specs, a drift reporter and an actuator")

// NewPlacementReconciler returns a reconciler over specs, reporter and
// actuator.
func NewPlacementReconciler(specs PlacementStore, reporter *DriftReporter, actuator *Actuator) (*PlacementReconciler, error) {
	if specs == nil || reporter == nil || actuator == nil {
		return nil, ErrPlacementReconcilerIncomplete
	}
	return &PlacementReconciler{specs: specs, reporter: reporter, actuator: actuator}, nil
}

// PlacementSweepFailure is one spec a sweep could not carry out.
type PlacementSweepFailure struct {
	Spec string
	Err  error
}

// PlacementSweep is what one sweep of a tenant did.
type PlacementSweep struct {
	TenantID string
	Results  []*ActuationResult
	Failures []PlacementSweepFailure
}

// Sweep reports and actuates each of the tenant's specs whose actuate is
// on. One spec's failure does not stop the others: it is listed in Failures.
// Only a failed spec list fails the sweep.
func (r *PlacementReconciler) Sweep(ctx context.Context, tenantID string) (*PlacementSweep, error) {
	specs, err := r.specs.ListPlacements(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("placement reconciler: list specs of tenant %q: %w", tenantID, err)
	}
	sweep := &PlacementSweep{TenantID: tenantID}
	for _, spec := range specs {
		if spec == nil || !spec.Actuate {
			continue
		}
		if err := ctx.Err(); err != nil {
			return sweep, err
		}
		report, err := r.reporter.ReportDrift(ctx, tenantID, spec.Name)
		if err != nil {
			sweep.Failures = append(sweep.Failures, PlacementSweepFailure{Spec: spec.Name, Err: fmt.Errorf("drift report: %w", err)})
			continue
		}
		result, err := r.actuator.Actuate(ctx, report)
		if err != nil {
			sweep.Failures = append(sweep.Failures, PlacementSweepFailure{Spec: spec.Name, Err: err})
			continue
		}
		sweep.Results = append(sweep.Results, result)
	}
	return sweep, nil
}

// ActuationInvalidError refuses an invalid record or input.
type ActuationInvalidError struct {
	Field  string
	Reason string
}

func (e *ActuationInvalidError) Error() string {
	return fmt.Sprintf("placement actuation: %s %s", e.Field, e.Reason)
}

func (e *ActuationInvalidError) Unwrap() error { return ErrActuationInvalid }

// ActuationRefusedError refuses to actuate a spec.
type ActuationRefusedError struct {
	TenantID string
	Spec     string
	Reason   string
}

func (e *ActuationRefusedError) Error() string {
	return fmt.Sprintf("placement actuation: spec %q of tenant %q refused: %s", e.Spec, e.TenantID, e.Reason)
}

func (e *ActuationRefusedError) Unwrap() error { return ErrActuationRefused }

// ActuationIncoherentError reports a stored record that does not describe
// its key.
type ActuationIncoherentError struct {
	TenantID string
	RecordID string
}

func (e *ActuationIncoherentError) Error() string {
	return fmt.Sprintf("placement actuation: stored record %q of tenant %q does not match its id", e.RecordID, e.TenantID)
}

func (e *ActuationIncoherentError) Unwrap() error { return ErrActuationIncoherent }
