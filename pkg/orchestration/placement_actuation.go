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

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// actuationKeyspace holds the tenant-scoped actuation records. It is a
// sibling of placementKeyspace and consentKeyspace, not a child, so neither a
// spec scan nor a consent scan ever sees a record.
const actuationKeyspace = "orch/placement-actuation/"

// actuationIDDomain separates the record-id hash from any other hash over the
// same fields.
const actuationIDDomain = "quicbaas/placement-actuation/v1"

// ActuationOutcome is what became of one move the actuator ordered.
type ActuationOutcome string

const (
	// ActuationRelocated: the Relocator moved the work to the destination.
	ActuationRelocated ActuationOutcome = "relocated"
	// ActuationFailed: the Relocator was called and returned an error.
	ActuationFailed ActuationOutcome = "failed"
	// ActuationAdmissionRefused: the destination refused admission, so the
	// Relocator was never called.
	ActuationAdmissionRefused ActuationOutcome = "admission_refused"
)

func (o ActuationOutcome) known() bool {
	switch o {
	case ActuationRelocated, ActuationFailed, ActuationAdmissionRefused:
		return true
	}
	return false
}

// Errors an ActuationLedger returns, matched with errors.Is.
var (
	ErrActuationInvalid    = errors.New("placement actuation: invalid record")
	ErrActuationNotFound   = errors.New("placement actuation: record not found")
	ErrActuationIncoherent = errors.New("placement actuation: stored record does not match its id")
)

// ActuationRecord is the durable account of one move the actuator ordered,
// whatever became of it. The actuator writes it, never the Relocator, so a
// Relocator that fails or lies cannot leave a move unrecorded.
//
// Its id hashes the move and the outcome, not the time or the detail: a move
// that fails and then succeeds leaves two records, and a repeat of one
// outcome collapses onto the record already stored.
type ActuationRecord struct {
	ID             string           `json:"id"`
	TenantID       string           `json:"tenant_id"`
	SpecName       string           `json:"spec_name"`
	SpecGeneration uint64           `json:"spec_generation"`
	Role           string           `json:"role"`
	WorkID         string           `json:"work_id"`
	FromHost       string           `json:"from_host"`
	ToHost         string           `json:"to_host"`
	FindingKind    DriftFindingKind `json:"finding_kind"`
	Outcome        ActuationOutcome `json:"outcome"`
	// Detail is the admission refusal or the Relocator's error; empty for a
	// relocation. It is not part of the id.
	Detail    string    `json:"detail,omitempty"`
	OrderedAt time.Time `json:"ordered_at"`
}

// RecordID returns the record's id: a SHA-256 over the domain, tenant, spec,
// generation, role, work, source, destination and outcome, each field length
// prefixed so no two field lists hash alike.
func (r *ActuationRecord) RecordID() string {
	h := sha256.New()
	writeConsentField(h, actuationIDDomain)
	writeConsentField(h, r.TenantID)
	writeConsentField(h, r.SpecName)
	writeConsentField(h, strconv.FormatUint(r.SpecGeneration, 10))
	writeConsentField(h, r.Role)
	writeConsentField(h, r.WorkID)
	writeConsentField(h, r.FromHost)
	writeConsentField(h, r.ToHost)
	writeConsentField(h, string(r.Outcome))
	return hex.EncodeToString(h.Sum(nil))
}

// validate refuses a record that does not name every field of its id.
func (r *ActuationRecord) validate() error {
	for _, f := range []struct{ name, value string }{
		{"tenant_id", r.TenantID}, {"spec_name", r.SpecName}, {"role", r.Role},
		{"work_id", r.WorkID}, {"from_host", r.FromHost}, {"to_host", r.ToHost},
		{"finding_kind", string(r.FindingKind)},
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
	if r.ID != "" && r.ID != r.RecordID() {
		return &ActuationInvalidError{Field: "id", Reason: "does not hash from the record"}
	}
	return nil
}

// coherent reports whether a stored record describes the key it was read from.
func (r *ActuationRecord) coherent(tenantID, id string) bool {
	return r.TenantID == tenantID && r.ID == id && r.RecordID() == id && r.Outcome.known()
}

// ActuationLedger stores the actuator's records, tenant scoped.
type ActuationLedger interface {
	// Record stores record under its id and returns the stored record and
	// whether this call stored it. It never overwrites: a record already
	// stored under the id is returned with stored false. An incomplete
	// record returns *ActuationInvalidError. A zero OrderedAt is set to now.
	Record(ctx context.Context, record ActuationRecord) (*ActuationRecord, bool, error)

	// Get returns one record, *ActuationNotFoundError, or, for a stored
	// record that does not describe its key, *ActuationIncoherentError.
	Get(ctx context.Context, tenantID, id string) (*ActuationRecord, error)

	// List returns the tenant's records ordered by id. A stored record that
	// does not decode or does not describe its key fails the list.
	List(ctx context.Context, tenantID string) ([]*ActuationRecord, error)
}

type actuationLedger struct {
	kv      interfaces.KVStore
	creator guardedCreator
	now     func() time.Time
}

// NewActuationLedger returns a ledger over kv. Records are only ever created,
// never swapped, so kv must offer PutIfAbsent; a nil KV or one without it is
// refused with *PlacementStoreUnguardedError.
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

func actuationKey(tenantID, id string) (string, error) {
	return entityKey(actuationKeyspace, tenantID, "actuation_id", id)
}

func (l *actuationLedger) Record(ctx context.Context, record ActuationRecord) (*ActuationRecord, bool, error) {
	if err := record.validate(); err != nil {
		return nil, false, err
	}
	record.ID = record.RecordID()
	if record.OrderedAt.IsZero() {
		record.OrderedAt = l.now()
	}
	key, err := actuationKey(record.TenantID, record.ID)
	if err != nil {
		return nil, false, err
	}
	data, err := json.Marshal(&record)
	if err != nil {
		return nil, false, fmt.Errorf("placement actuation %q: encode: %w", record.ID, err)
	}
	stored, err := l.creator.PutIfAbsent(ctx, key, data)
	if err != nil {
		return nil, false, fmt.Errorf("placement actuation %q: create: %w", record.ID, err)
	}
	if stored {
		return &record, true, nil
	}
	existing, err := l.read(ctx, record.TenantID, record.ID, key)
	if err != nil {
		return nil, false, err
	}
	return existing, false, nil
}

func (l *actuationLedger) Get(ctx context.Context, tenantID, id string) (*ActuationRecord, error) {
	key, err := actuationKey(tenantID, id)
	if err != nil {
		return nil, err
	}
	return l.read(ctx, tenantID, id, key)
}

func (l *actuationLedger) List(ctx context.Context, tenantID string) ([]*ActuationRecord, error) {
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
		records = append(records, rec)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	return records, nil
}

func (l *actuationLedger) read(ctx context.Context, tenantID, id, key string) (*ActuationRecord, error) {
	raw, err := l.kv.Get(ctx, key)
	if err != nil {
		if qerrors.IsNotFound(err) {
			return nil, &ActuationNotFoundError{TenantID: tenantID, ID: id}
		}
		return nil, fmt.Errorf("placement actuation %q: read: %w", id, err)
	}
	if raw == nil {
		return nil, &ActuationNotFoundError{TenantID: tenantID, ID: id}
	}
	return decodeActuation(tenantID, id, raw)
}

// decodeActuation decodes a record read from id's key in tenantID and
// refuses one that does not describe that key.
func decodeActuation(tenantID, id string, raw []byte) (*ActuationRecord, error) {
	var rec ActuationRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("placement actuation %q: decode: %w", id, err)
	}
	if !rec.coherent(tenantID, id) {
		return nil, &ActuationIncoherentError{TenantID: tenantID, ID: id}
	}
	return &rec, nil
}

// ActuationInvalidError refuses a record that does not name its move.
type ActuationInvalidError struct {
	Field  string
	Reason string
}

func (e *ActuationInvalidError) Error() string {
	return fmt.Sprintf("placement actuation: %s %s", e.Field, e.Reason)
}
func (e *ActuationInvalidError) Unwrap() error { return ErrActuationInvalid }

// ActuationNotFoundError reports no record under the id.
type ActuationNotFoundError struct {
	TenantID string
	ID       string
}

func (e *ActuationNotFoundError) Error() string {
	return fmt.Sprintf("placement actuation %q: not found for tenant %q", e.ID, e.TenantID)
}
func (e *ActuationNotFoundError) Unwrap() error { return ErrActuationNotFound }

// ActuationIncoherentError reports a stored record that does not describe its
// key: its body does not hash to its id, or it names another tenant.
type ActuationIncoherentError struct {
	TenantID string
	ID       string
}

func (e *ActuationIncoherentError) Error() string {
	return fmt.Sprintf("placement actuation %q: stored record for tenant %q does not match its key", e.ID, e.TenantID)
}
func (e *ActuationIncoherentError) Unwrap() error { return ErrActuationIncoherent }
