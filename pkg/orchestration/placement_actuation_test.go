// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const actuationTenant = "tenant-a"

// recordingRelocator records every move and fails while fail is set.
type recordingRelocator struct {
	moves []PlacementMove
	fail  error
}

func (r *recordingRelocator) Relocate(_ context.Context, move PlacementMove) error {
	r.moves = append(r.moves, move)
	return r.fail
}

// hostAdmission refuses the hosts in refuse and fails on the hosts in broken.
type hostAdmission struct {
	refuse map[string]bool
	broken map[string]bool
	asked  []string
}

func (h *hostAdmission) AdmitDestination(_ context.Context, _, host, _ string) (*FleetNodeRefusal, error) {
	h.asked = append(h.asked, host)
	if h.broken[host] {
		return nil, errors.New("registry unreachable")
	}
	if h.refuse[host] {
		return &FleetNodeRefusal{NodeID: "n-" + host, Host: host, Reason: FleetAdmissionNoRoom, Detail: "full"}, nil
	}
	return nil, nil
}

type actuationRig struct {
	relocator *recordingRelocator
	admission *hostAdmission
	ledger    ActuationLedger
	consent   ConsentLedger
	kv        *consentKV
}

func newActuationRig(t *testing.T) *actuationRig {
	t.Helper()
	kv := &consentKV{KVStore: NewMemoryTaskKV()}
	ledger, err := NewActuationLedger(kv)
	if err != nil {
		t.Fatalf("NewActuationLedger: %v", err)
	}
	consent, err := NewConsentLedger(kv)
	if err != nil {
		t.Fatalf("NewConsentLedger: %v", err)
	}
	return &actuationRig{
		relocator: &recordingRelocator{},
		admission: &hostAdmission{refuse: map[string]bool{}, broken: map[string]bool{}},
		ledger:    ledger, consent: consent, kv: kv,
	}
}

func (r *actuationRig) actuator(t *testing.T, opts ...ActuatorOption) *Actuator {
	t.Helper()
	a, err := NewActuator(r.relocator, r.admission, r.ledger, opts...)
	if err != nil {
		t.Fatalf("NewActuator: %v", err)
	}
	return a
}

// driftFor returns a report with one relocate finding for work w1 on host
// bad, with destinations good1 and good2.
func driftFor(role string, disposition PlacementDisposition, generation uint64) *DriftReport {
	return &DriftReport{
		TenantID: actuationTenant, Spec: "runners", Role: role, Generation: generation,
		Disposition: disposition, ObservedWork: 1, AdmissibleHosts: []string{"good1", "good2"},
		Findings: []DriftFinding{
			{Kind: DriftHostNotAdmitted, Field: "hosts", Host: "bad", WorkID: "w1",
				Remedy: relocateRemedy("bad", []string{"good1", "good2"})},
			// Not a move: no work named, and no candidate.
			{Kind: DriftHostCountShort, Field: "host_count", Remedy: DriftRemedy{Action: DriftRemedyOperatorDecision}},
			{Kind: DriftCapabilityMissing, Host: "lone", WorkID: "w2", Remedy: relocateRemedy("lone", nil)},
		},
	}
}

func TestActuatorDispositionPartition(t *testing.T) {
	ctx := context.Background()
	rig := newActuationRig(t)
	a := rig.actuator(t)

	records, err := a.Actuate(ctx, driftFor("ci", PlacementForbidden, 1))
	if err != nil || len(records) != 0 {
		t.Fatalf("forbidden: records=%v err=%v, want none", records, err)
	}
	for _, d := range []PlacementDisposition{PlacementUnclassified, "", "sideways"} {
		_, err := a.Actuate(ctx, driftFor("batch", d, 1))
		var refused *PlacementActuationRefusedError
		if !errors.As(err, &refused) || !errors.Is(err, ErrPlacementActuationRefused) {
			t.Fatalf("disposition %q: err=%v, want PlacementActuationRefusedError", d, err)
		}
	}
	if _, err := a.Actuate(ctx, nil); !errors.Is(err, ErrPlacementActuationRefused) {
		t.Fatalf("nil report: err=%v", err)
	}
	if len(rig.relocator.moves) != 0 || len(rig.admission.asked) != 0 {
		t.Fatalf("a refused or forbidden actuation reached a port: moves=%v asked=%v", rig.relocator.moves, rig.admission.asked)
	}
	if all, _ := rig.ledger.List(ctx, actuationTenant, nil); len(all) != 0 {
		t.Fatalf("records written: %v", all)
	}
}

func TestActuatorFungibleMoveIsAutomatic(t *testing.T) {
	ctx := context.Background()
	rig := newActuationRig(t)
	records, err := rig.actuator(t).Actuate(ctx, driftFor("ci", PlacementAutomatic, 3))
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(records) != 1 || records[0].Outcome != ActuationMoved || records[0].DestinationHost != "good1" {
		t.Fatalf("records = %+v, want one move to good1", records)
	}
	want := PlacementMove{TenantID: actuationTenant, SpecName: "runners", SpecGeneration: 3, Role: "ci",
		WorkID: "w1", SourceHost: "bad", DestinationHost: "good1"}
	if len(rig.relocator.moves) != 1 || rig.relocator.moves[0] != want {
		t.Fatalf("moves = %+v, want %+v", rig.relocator.moves, want)
	}
	listed, err := rig.ledger.List(ctx, actuationTenant, &ActuationFilter{Outcome: ActuationMoved})
	if err != nil || len(listed) != 1 || listed[0].ID != records[0].ID {
		t.Fatalf("listed = %+v err=%v", listed, err)
	}
}

func TestActuatorAdmissionRefusalIsRecordedNotMoved(t *testing.T) {
	ctx := context.Background()
	rig := newActuationRig(t)
	rig.admission.refuse["good1"] = true
	rig.admission.refuse["good2"] = true
	records, err := rig.actuator(t).Actuate(ctx, driftFor("review", PlacementAutomatic, 1))
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(records) != 1 || records[0].Outcome != ActuationAdmissionRefused || records[0].DestinationHost != "" {
		t.Fatalf("records = %+v, want one admission refusal", records)
	}
	if !strings.Contains(records[0].Detail, "good1") || !strings.Contains(records[0].Detail, "good2") {
		t.Fatalf("detail %q does not name both refusals", records[0].Detail)
	}
	if len(rig.relocator.moves) != 0 {
		t.Fatalf("a refused destination was moved to: %v", rig.relocator.moves)
	}

	// One refusal falls through to the next admitted destination.
	delete(rig.admission.refuse, "good2")
	records, err = rig.actuator(t).Actuate(ctx, driftFor("review", PlacementAutomatic, 1))
	if err != nil || len(records) != 1 || records[0].DestinationHost != "good2" || records[0].Outcome != ActuationMoved {
		t.Fatalf("records = %+v err=%v, want a move to good2", records, err)
	}
}

func TestActuatorAdmissionErrorFailsActuation(t *testing.T) {
	rig := newActuationRig(t)
	rig.admission.broken["good1"] = true
	if _, err := rig.actuator(t).Actuate(context.Background(), driftFor("ci", PlacementAutomatic, 1)); err == nil {
		t.Fatal("an unanswered admission question did not fail the actuation")
	}
	if len(rig.relocator.moves) != 0 {
		t.Fatalf("moved without an admission answer: %v", rig.relocator.moves)
	}
}

func TestActuatorFailThenSucceedLeavesTwoRecords(t *testing.T) {
	ctx := context.Background()
	rig := newActuationRig(t)
	a := rig.actuator(t)
	rig.relocator.fail = errors.New("spawn refused")
	first, err := a.Actuate(ctx, driftFor("ci", PlacementAutomatic, 1))
	if err != nil || len(first) != 1 || first[0].Outcome != ActuationFailed || first[0].Detail != "spawn refused" {
		t.Fatalf("first = %+v err=%v, want a recorded failure", first, err)
	}
	rig.relocator.fail = nil
	for i := 0; i < 2; i++ {
		if _, err := a.Actuate(ctx, driftFor("ci", PlacementAutomatic, 1)); err != nil {
			t.Fatalf("Actuate: %v", err)
		}
	}
	all, err := rig.ledger.List(ctx, actuationTenant, &ActuationFilter{WorkID: "w1"})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 2 || all[0].ID == all[1].ID {
		t.Fatalf("records = %+v, want a failure and one collapsed success", all)
	}
	outcomes := map[ActuationOutcome]bool{all[0].Outcome: true, all[1].Outcome: true}
	if !outcomes[ActuationFailed] || !outcomes[ActuationMoved] {
		t.Fatalf("outcomes = %v", outcomes)
	}
}

func TestActuatorCustodyRoleWithoutConsentedMoves(t *testing.T) {
	ctx := context.Background()
	rig := newActuationRig(t)
	records, err := rig.actuator(t).Actuate(ctx, driftFor("agent", PlacementNeedsConsent, 1))
	if err != nil || len(records) != 1 || records[0].Outcome != ActuationCustodyUnavailable {
		t.Fatalf("records = %+v err=%v, want custody_unavailable", records, err)
	}
	if len(rig.relocator.moves) != 0 || len(rig.admission.asked) != 0 {
		t.Fatalf("a custody move reached a port: %v %v", rig.relocator.moves, rig.admission.asked)
	}
	if pending, _ := rig.consent.List(ctx, actuationTenant, ""); len(pending) != 0 {
		t.Fatalf("a consent request was raised for a move that cannot be carried out: %v", pending)
	}
}

func TestActuatorConsentedMoveNeedsGrant(t *testing.T) {
	ctx := context.Background()
	rig := newActuationRig(t)
	a := rig.actuator(t, WithConsentedMoves(rig.consent))

	records, err := a.Actuate(ctx, driftFor("agent", PlacementNeedsConsent, 1))
	if err != nil || len(records) != 1 || records[0].Outcome != ActuationAwaitingConsent || records[0].ConsentRequestID == "" {
		t.Fatalf("records = %+v err=%v, want awaiting_consent", records, err)
	}
	if len(rig.relocator.moves) != 0 {
		t.Fatalf("a move without a grant called the Relocator: %v", rig.relocator.moves)
	}
	requestID := records[0].ConsentRequestID
	if _, err := rig.consent.Answer(ctx, actuationTenant, requestID, ConsentAnswer{State: ConsentGranted, By: "operator"}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	records, err = a.Actuate(ctx, driftFor("agent", PlacementNeedsConsent, 1))
	if err != nil || len(records) != 1 || records[0].Outcome != ActuationMoved || records[0].ConsentRequestID != requestID {
		t.Fatalf("records = %+v err=%v, want a move under the grant", records, err)
	}
	if len(rig.relocator.moves) != 1 {
		t.Fatalf("moves = %v, want one", rig.relocator.moves)
	}

	// A new spec generation voids the grant.
	records, err = a.Actuate(ctx, driftFor("agent", PlacementNeedsConsent, 2))
	if err != nil || len(records) != 1 || records[0].Outcome != ActuationAwaitingConsent || records[0].ConsentRequestID == requestID {
		t.Fatalf("records = %+v err=%v, want a new pending request", records, err)
	}
	if _, err := rig.consent.Answer(ctx, actuationTenant, records[0].ConsentRequestID, ConsentAnswer{State: ConsentRefused, By: "operator", Reason: "no"}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	records, err = a.Actuate(ctx, driftFor("agent", PlacementNeedsConsent, 2))
	if err != nil || len(records) != 1 || records[0].Outcome != ActuationConsentRefused {
		t.Fatalf("records = %+v err=%v, want consent_refused", records, err)
	}
	if len(rig.relocator.moves) != 1 {
		t.Fatalf("a refused or ungranted move called the Relocator: %v", rig.relocator.moves)
	}
}

func TestActuatorUnreadableConsentLedgerFails(t *testing.T) {
	ctx := context.Background()
	rig := newActuationRig(t)
	a := rig.actuator(t, WithConsentedMoves(rig.consent))
	move := ConsentMove{SpecName: "runners", SpecGeneration: 1, Class: "agent", WorkID: "w1", SourceHost: "bad"}
	key, err := consentKey(actuationTenant, move.RequestID(actuationTenant))
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.kv.Put(ctx, key, []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Actuate(ctx, driftFor("agent", PlacementNeedsConsent, 1)); err == nil {
		t.Fatal("an unreadable consent ledger did not fail the actuation")
	}
	if len(rig.relocator.moves) != 0 {
		t.Fatalf("moved on an unreadable ledger: %v", rig.relocator.moves)
	}
}

func TestActuationLedgerRefusals(t *testing.T) {
	ctx := context.Background()
	if _, err := NewActuationLedger(nil); err == nil {
		t.Fatal("nil store accepted")
	}
	if _, err := NewActuationLedger(&consentplainKV{KVStore: NewMemoryTaskKV()}); !errors.Is(err, ErrPlacementStoreUnguarded) {
		t.Fatalf("unguarded store: err=%v", err)
	}
	rig := newActuationRig(t)
	if _, err := rig.ledger.Record(ctx, &ActuationRecord{TenantID: actuationTenant, SpecName: "s", WorkID: "w", SourceHost: "h", Outcome: "teleported"}); !errors.Is(err, ErrActuationInvalid) {
		t.Fatalf("unknown outcome: err=%v", err)
	}
	if _, err := rig.ledger.Record(ctx, &ActuationRecord{TenantID: actuationTenant, SpecName: "s", SourceHost: "h", Outcome: ActuationMoved}); !errors.Is(err, ErrActuationInvalid) {
		t.Fatalf("unnamed work: err=%v", err)
	}
	if _, err := rig.ledger.List(ctx, actuationTenant, &ActuationFilter{Outcome: "teleported"}); !errors.Is(err, ErrActuationInvalid) {
		t.Fatalf("unknown filter outcome: err=%v", err)
	}
	stored, err := rig.ledger.Record(ctx, &ActuationRecord{TenantID: actuationTenant, SpecName: "s", WorkID: "w", SourceHost: "h", Outcome: ActuationMoved})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	// A stored record rewritten to claim another outcome no longer
	// describes its key, and fails the list.
	key, err := entityKey(actuationKeyspace, actuationTenant, "id", stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.kv.Put(ctx, key, []byte(`{"id":"`+stored.ID+`","tenant_id":"`+actuationTenant+`","spec_name":"s","work_id":"w","source_host":"h","outcome":"failed"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.ledger.List(ctx, actuationTenant, nil); !errors.Is(err, ErrActuationInvalid) {
		t.Fatalf("tampered record: err=%v", err)
	}
	if _, err := NewActuator(nil, rig.admission, rig.ledger); !errors.Is(err, ErrActuatorIncomplete) {
		t.Fatalf("no relocator: err=%v", err)
	}
	if _, err := NewActuator(rig.relocator, rig.admission, rig.ledger, WithConsentedMoves(nil)); !errors.Is(err, ErrActuatorIncomplete) {
		t.Fatalf("consented moves without a ledger: err=%v", err)
	}
}
