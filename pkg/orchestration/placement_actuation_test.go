// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

const actuationTenant = "tenant-a"

// recordingRelocator records every move it is ordered and fails the ones
// failFor names.
type recordingRelocator struct {
	moves   []PlacementRelocation
	failFor map[string]error
	during  func(PlacementRelocation)
}

func (r *recordingRelocator) Relocate(_ context.Context, move PlacementRelocation) error {
	r.moves = append(r.moves, move)
	if r.during != nil {
		r.during(move)
	}
	return r.failFor[move.To]
}

// scriptedAdmitter refuses or fails the hosts named, and admits the rest.
type scriptedAdmitter struct {
	refuse map[string]bool
	fail   map[string]error
	asked  []string
}

func (a *scriptedAdmitter) AdmitDestination(_ context.Context, _, _, host string) (*FleetNodeRefusal, error) {
	a.asked = append(a.asked, host)
	if err := a.fail[host]; err != nil {
		return nil, err
	}
	if a.refuse[host] {
		return &FleetNodeRefusal{NodeID: "n-" + host, Host: host, Reason: FleetAdmissionNoRoom, Detail: "full"}, nil
	}
	return nil, nil
}

type actuationFixture struct {
	kv        interfaces.KVStore
	specs     PlacementStore
	consent   ConsentLedger
	ledger    ActuationLedger
	relocator *recordingRelocator
	admitter  *scriptedAdmitter
	work      *staticPlacementWork
	reporter  *DriftReporter
}

func newActuationFixture(t *testing.T, running ...PlacementWork) *actuationFixture {
	t.Helper()
	f := &actuationFixture{
		kv:        NewMemoryTaskKV(),
		relocator: &recordingRelocator{},
		admitter:  &scriptedAdmitter{},
		work:      &staticPlacementWork{work: running},
	}
	var err error
	if f.specs, err = NewPlacementStore(f.kv); err != nil {
		t.Fatalf("NewPlacementStore: %v", err)
	}
	if f.consent, err = NewConsentLedger(f.kv); err != nil {
		t.Fatalf("NewConsentLedger: %v", err)
	}
	if f.ledger, err = NewActuationLedger(f.kv); err != nil {
		t.Fatalf("NewActuationLedger: %v", err)
	}
	f.reporter = mustDriftReporter(t, f.specs, &staticPlacementInventory{hosts: driftFleet()}, f.work)
	return f
}

func (f *actuationFixture) actuator(t *testing.T, config ActuatorConfig) *Actuator {
	t.Helper()
	a, err := NewActuator(f.specs, f.consent, f.ledger, f.relocator, f.admitter, f.kv, config)
	if err != nil {
		t.Fatalf("NewActuator: %v", err)
	}
	return a
}

func (f *actuationFixture) declare(t *testing.T, spec *PlacementSpec) *PlacementSpec {
	t.Helper()
	stored, err := f.specs.DeclarePlacement(context.Background(), actuationTenant, spec)
	if err != nil {
		t.Fatalf("declare: %v", err)
	}
	return stored
}

func (f *actuationFixture) report(t *testing.T, name string) *DriftReport {
	t.Helper()
	report, err := f.reporter.ReportDrift(context.Background(), actuationTenant, name)
	if err != nil {
		t.Fatalf("ReportDrift: %v", err)
	}
	return report
}

func (f *actuationFixture) records(t *testing.T) []*ActuationRecord {
	t.Helper()
	records, err := f.ledger.List(context.Background(), actuationTenant, nil)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return records
}

func roleWork(role, id, host string) PlacementWork {
	return PlacementWork{TenantID: actuationTenant, ID: id, Role: role, Host: host}
}

// reviewsOnH1H2 admits h1 and h2; work on h3 is drift.
func reviewsOnH1H2(actuate bool) *PlacementSpec {
	return &PlacementSpec{Name: "reviews", Role: "review", Hosts: []string{"h1", "h2"}, Actuate: actuate}
}

func TestActuator_AutomaticMoveRelocatesAndRecords(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s1", "h1"), roleWork("review", "s3", "h3"))
	spec := f.declare(t, reviewsOnH1H2(true))

	result, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), f.report(t, "reviews"))
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(f.relocator.moves) != 1 {
		t.Fatalf("moves = %+v, want one", f.relocator.moves)
	}
	move := f.relocator.moves[0]
	if move.WorkID != "s3" || move.From != "h3" || move.To != "h1" || move.SpecGeneration != spec.Generation || move.ConsentRequestID != "" {
		t.Fatalf("move = %+v", move)
	}
	records := f.records(t)
	if len(records) != 1 || records[0].Outcome != ActuationRelocated || records[0].To != "h1" ||
		records[0].Disposition != PlacementAutomatic || records[0].ID != actuationRecordID(records[0]) {
		t.Fatalf("records = %+v", records)
	}
	if len(result.Records) != 1 || result.Records[0].ID != records[0].ID || len(result.Skipped) != 0 {
		t.Fatalf("result = %+v", result)
	}
}

func TestActuator_AdmissionRefusalIsRecordedNotMoved(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	f.declare(t, reviewsOnH1H2(true))
	f.admitter.refuse = map[string]bool{"h1": true}

	if _, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), f.report(t, "reviews")); err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(f.relocator.moves) != 1 || f.relocator.moves[0].To != "h2" {
		t.Fatalf("moves = %+v, want one to h2", f.relocator.moves)
	}
	outcomes := map[string]ActuationOutcome{}
	for _, r := range f.records(t) {
		outcomes[r.To] = r.Outcome
	}
	if outcomes["h1"] != ActuationAdmissionRefused || outcomes["h2"] != ActuationRelocated || len(outcomes) != 2 {
		t.Fatalf("outcomes = %v", outcomes)
	}
}

func TestActuator_EveryDestinationRefusedMovesNothing(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	f.declare(t, reviewsOnH1H2(true))
	f.admitter.refuse = map[string]bool{"h1": true}
	f.admitter.fail = map[string]error{"h2": errors.New("registry unreachable")}

	result, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), f.report(t, "reviews"))
	if err == nil || !strings.Contains(err.Error(), "registry unreachable") {
		t.Fatalf("Actuate error = %v, want the admission failure", err)
	}
	if len(f.relocator.moves) != 0 {
		t.Fatalf("an admission refusal or failure moved work: %+v", f.relocator.moves)
	}
	outcomes := map[string]ActuationOutcome{}
	for _, r := range f.records(t) {
		outcomes[r.To] = r.Outcome
	}
	if outcomes["h1"] != ActuationAdmissionRefused || outcomes["h2"] != ActuationAdmissionFailed {
		t.Fatalf("outcomes = %v", outcomes)
	}
	if len(result.Skipped) != 1 || result.Skipped[0].Reason != ActuationSkipNoDestination {
		t.Fatalf("skipped = %+v", result.Skipped)
	}
}

func TestActuator_FailThenSucceedLeavesTwoRecords(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	f.declare(t, reviewsOnH1H2(true))
	f.relocator.failFor = map[string]error{"h1": errors.New("spawn refused")}
	actuator := f.actuator(t, ActuatorConfig{})

	_, err := actuator.Actuate(context.Background(), f.report(t, "reviews"))
	if err == nil || !strings.Contains(err.Error(), "spawn refused") {
		t.Fatalf("first Actuate error = %v, want the relocate failure", err)
	}
	// A failed move releases its claim, so the next sweep retries at once.
	f.relocator.failFor = nil
	if _, err := actuator.Actuate(context.Background(), f.report(t, "reviews")); err != nil {
		t.Fatalf("second Actuate: %v", err)
	}
	records := f.records(t)
	if len(records) != 2 {
		t.Fatalf("records = %+v, want a failure and a success", records)
	}
	got := map[ActuationOutcome]bool{}
	for _, r := range records {
		got[r.Outcome] = true
		if r.To != "h1" {
			t.Fatalf("record %+v, want to h1", r)
		}
	}
	if !got[ActuationRelocateFailed] || !got[ActuationRelocated] {
		t.Fatalf("outcomes = %v", got)
	}
	if len(f.relocator.moves) != 2 {
		t.Fatalf("moves = %d, want one per sweep", len(f.relocator.moves))
	}
}

func TestActuator_AMovedWorkKeepsItsClaimUntilItExpires(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	f.declare(t, reviewsOnH1H2(true))
	actuator := f.actuator(t, ActuatorConfig{ClaimTTL: time.Minute})
	clock := time.Now().UTC()
	actuator.claims.now = func() time.Time { return clock }

	if _, err := actuator.Actuate(context.Background(), f.report(t, "reviews")); err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	// The re-spawn has not shown up yet, so the report still names s3 on h3.
	result, err := actuator.Actuate(context.Background(), f.report(t, "reviews"))
	if err != nil {
		t.Fatalf("Actuate again: %v", err)
	}
	if len(f.relocator.moves) != 1 || len(result.Skipped) != 1 || result.Skipped[0].Reason != ActuationSkipClaimed {
		t.Fatalf("moves = %d, skipped = %+v; want the live claim to hold the second sweep off", len(f.relocator.moves), result.Skipped)
	}
	clock = clock.Add(2 * time.Minute)
	if _, err := actuator.Actuate(context.Background(), f.report(t, "reviews")); err != nil {
		t.Fatalf("Actuate after expiry: %v", err)
	}
	if len(f.relocator.moves) != 2 {
		t.Fatalf("moves = %d, want the expired claim taken over", len(f.relocator.moves))
	}
	// The same result twice collapses onto one record.
	if records := f.records(t); len(records) != 1 {
		t.Fatalf("records = %+v, want one relocated record", records)
	}
}

func TestActuator_TwoReplicasOrderAMoveOnce(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	f.declare(t, reviewsOnH1H2(true))
	first := f.actuator(t, ActuatorConfig{})
	second := f.actuator(t, ActuatorConfig{})
	report := f.report(t, "reviews")

	var secondResult *ActuationResult
	f.relocator.during = func(PlacementRelocation) {
		f.relocator.during = nil
		var err error
		if secondResult, err = second.Actuate(context.Background(), report); err != nil {
			t.Errorf("second replica: %v", err)
		}
	}
	if _, err := first.Actuate(context.Background(), report); err != nil {
		t.Fatalf("first replica: %v", err)
	}
	if len(f.relocator.moves) != 1 {
		t.Fatalf("moves = %+v, want one across both replicas", f.relocator.moves)
	}
	if secondResult == nil || len(secondResult.Skipped) != 1 || secondResult.Skipped[0].Reason != ActuationSkipClaimed {
		t.Fatalf("second replica result = %+v, want the move skipped as claimed", secondResult)
	}
}

func TestActuator_ForbiddenMovesNothing(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	f.declare(t, reviewsOnH1H2(false))

	result, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), f.report(t, "reviews"))
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(f.relocator.moves) != 0 || len(f.admitter.asked) != 0 || len(f.records(t)) != 0 {
		t.Fatalf("a forbidden spec moved, asked or recorded: %+v %v", f.relocator.moves, f.admitter.asked)
	}
	if result.Disposition != PlacementForbidden || len(result.Skipped) != 1 || result.Skipped[0].Reason != ActuationSkipForbidden {
		t.Fatalf("result = %+v", result)
	}
}

func TestActuator_UnclassifiedRoleIsRefused(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("batch", "s3", "h3"))
	f.declare(t, &PlacementSpec{Name: "batch", Role: "batch", Hosts: []string{"h1"}, Actuate: true})

	_, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), f.report(t, "batch"))
	if !errors.Is(err, ErrActuationRefused) {
		t.Fatalf("Actuate error = %v, want ErrActuationRefused", err)
	}
	if len(f.relocator.moves) != 0 {
		t.Fatalf("an unclassified role moved: %+v", f.relocator.moves)
	}
}

func TestActuator_RefusesAReportTheSpecHasMovedPast(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	spec := f.declare(t, reviewsOnH1H2(true))
	report := f.report(t, "reviews")
	edit := spec.clone()
	edit.Hosts = []string{"h1", "h2", "h3"}
	edited := f.declare(t, edit)

	_, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), report)
	if !errors.Is(err, ErrActuationRefused) {
		t.Fatalf("Actuate error = %v, want ErrActuationRefused", err)
	}
	if len(f.relocator.moves) != 0 {
		t.Fatalf("a stale report moved work: %+v", f.relocator.moves)
	}
	// A report whose generation or disposition was forged is refused the
	// same way.
	forgedGeneration := f.report(t, "reviews")
	forgedGeneration.Generation = edited.Generation + 1
	if _, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), forgedGeneration); !errors.Is(err, ErrActuationRefused) {
		t.Fatalf("Actuate of a forged generation = %v, want ErrActuationRefused", err)
	}
	forgedDisposition := f.report(t, "reviews")
	forgedDisposition.Disposition = PlacementNeedsConsent
	if _, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), forgedDisposition); !errors.Is(err, ErrActuationRefused) {
		t.Fatalf("Actuate of a forged disposition = %v, want ErrActuationRefused", err)
	}
	if _, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), nil); !errors.Is(err, ErrActuationRefused) {
		t.Fatalf("Actuate(nil) = %v, want ErrActuationRefused", err)
	}
}

func TestActuator_SpecReadFailureRefuses(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	f.declare(t, reviewsOnH1H2(true))
	report := f.report(t, "reviews")
	if err := f.specs.WithdrawPlacement(context.Background(), actuationTenant, "reviews"); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if _, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), report); !errors.Is(err, ErrPlacementNotFound) {
		t.Fatalf("Actuate after withdraw = %v, want ErrPlacementNotFound", err)
	}
	if len(f.relocator.moves) != 0 {
		t.Fatalf("a withdrawn spec moved work: %+v", f.relocator.moves)
	}
}

func agentsOnH1H2() *PlacementSpec {
	return &PlacementSpec{Name: "agents", Role: "agent", Hosts: []string{"h1", "h2"}, Actuate: true}
}

func TestActuator_CustodyIsReportedNotActuatedUntilEnabled(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("agent", "a3", "h3"))
	f.declare(t, agentsOnH1H2())

	result, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), f.report(t, "agents"))
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(f.relocator.moves) != 0 || len(result.Skipped) != 1 || result.Skipped[0].Reason != ActuationSkipCustodyUnavailable {
		t.Fatalf("moves = %+v, skipped = %+v", f.relocator.moves, result.Skipped)
	}
	requests, err := f.consent.List(context.Background(), actuationTenant, "")
	if err != nil || len(requests) != 0 {
		t.Fatalf("consent requests = %+v, %v; want none raised while custody moves are off", requests, err)
	}
}

func TestActuator_CustodyMoveWaitsForAGrant(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("agent", "a3", "h3"))
	f.declare(t, agentsOnH1H2())
	actuator := f.actuator(t, ActuatorConfig{CustodyMoves: true})
	ctx := context.Background()

	result, err := actuator.Actuate(ctx, f.report(t, "agents"))
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(f.relocator.moves) != 0 || len(f.admitter.asked) != 0 {
		t.Fatalf("a move without a grant reached the relocator or admission: %+v %v", f.relocator.moves, f.admitter.asked)
	}
	if len(result.Skipped) != 1 || result.Skipped[0].Reason != ActuationSkipConsentPending || result.Skipped[0].ConsentRequestID == "" {
		t.Fatalf("skipped = %+v", result.Skipped)
	}
	requestID := result.Skipped[0].ConsentRequestID

	if _, err := f.consent.Answer(ctx, actuationTenant, requestID, ConsentAnswer{State: ConsentGranted, By: "operator"}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if _, err := actuator.Actuate(ctx, f.report(t, "agents")); err != nil {
		t.Fatalf("Actuate after grant: %v", err)
	}
	if len(f.relocator.moves) != 1 || f.relocator.moves[0].ConsentRequestID != requestID {
		t.Fatalf("moves = %+v, want one under the grant", f.relocator.moves)
	}
	records := f.records(t)
	if len(records) != 1 || records[0].ConsentRequestID != requestID || records[0].Disposition != PlacementNeedsConsent {
		t.Fatalf("records = %+v", records)
	}
}

func TestActuator_RefusedConsentNeverMoves(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("agent", "a3", "h3"))
	f.declare(t, agentsOnH1H2())
	actuator := f.actuator(t, ActuatorConfig{CustodyMoves: true})
	ctx := context.Background()

	result, err := actuator.Actuate(ctx, f.report(t, "agents"))
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	requestID := result.Skipped[0].ConsentRequestID
	if _, err := f.consent.Answer(ctx, actuationTenant, requestID, ConsentAnswer{State: ConsentRefused, By: "operator"}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	result, err = actuator.Actuate(ctx, f.report(t, "agents"))
	if err != nil {
		t.Fatalf("Actuate after refusal: %v", err)
	}
	if len(f.relocator.moves) != 0 || len(result.Skipped) != 1 || result.Skipped[0].Reason != ActuationSkipConsentRefused {
		t.Fatalf("moves = %+v, skipped = %+v", f.relocator.moves, result.Skipped)
	}
}

func TestActuator_UnreadableConsentLedgerNeverMoves(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("agent", "a3", "h3"))
	f.declare(t, agentsOnH1H2())
	boom := errors.New("ledger unreadable")
	broken, err := NewConsentLedger(&consentKV{KVStore: NewMemoryTaskKV(), getErr: boom})
	if err != nil {
		t.Fatalf("NewConsentLedger: %v", err)
	}
	// Seed a request so the raise falls through to the failing read.
	if _, err := broken.Raise(context.Background(), actuationTenant, ConsentMove{
		SpecName: "agents", SpecGeneration: 1, Class: "agent", WorkID: "a3", SourceHost: "h3",
	}); err != nil {
		t.Fatalf("seed raise: %v", err)
	}
	f.consent = broken
	_, err = f.actuator(t, ActuatorConfig{CustodyMoves: true}).Actuate(context.Background(), f.report(t, "agents"))
	if !errors.Is(err, boom) {
		t.Fatalf("Actuate error = %v, want the ledger failure", err)
	}
	if len(f.relocator.moves) != 0 {
		t.Fatalf("an unreadable ledger moved work: %+v", f.relocator.moves)
	}
}

func TestActuator_NoCandidateIsSkipped(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s1", "h1"))
	f.declare(t, &PlacementSpec{Name: "reviews", Role: "review", Hosts: []string{"h1"},
		RequiredCapabilities: []string{"tpu"}, Actuate: true})

	result, err := f.actuator(t, ActuatorConfig{}).Actuate(context.Background(), f.report(t, "reviews"))
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(f.relocator.moves) != 0 || len(result.Skipped) != 1 || result.Skipped[0].Reason != ActuationSkipNoCandidate {
		t.Fatalf("moves = %+v, skipped = %+v", f.relocator.moves, result.Skipped)
	}
}

func TestNewActuator_RefusesMissingCollaborators(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t)
	if _, err := NewActuator(f.specs, f.consent, f.ledger, nil, f.admitter, f.kv, ActuatorConfig{}); !errors.Is(err, ErrActuatorIncomplete) {
		t.Fatalf("no relocator = %v", err)
	}
	if _, err := NewActuator(f.specs, f.consent, f.ledger, f.relocator, nil, f.kv, ActuatorConfig{}); !errors.Is(err, ErrActuatorIncomplete) {
		t.Fatalf("no admitter = %v", err)
	}
	if _, err := NewActuator(f.specs, f.consent, f.ledger, f.relocator, f.admitter, &consentplainKV{KVStore: NewMemoryTaskKV()}, ActuatorConfig{}); !errors.Is(err, ErrPlacementStoreUnguarded) {
		t.Fatalf("unguarded claims store = %v", err)
	}
}

func testActuationRecord(tenantID string, outcome ActuationOutcome) *ActuationRecord {
	return &ActuationRecord{TenantID: tenantID, SpecName: "reviews", SpecGeneration: 1, Role: "review",
		Disposition: PlacementAutomatic, WorkID: "s3", From: "h3", To: "h1", Outcome: outcome}
}

func TestActuationLedger_RepeatCollapsesAndOutcomeIsInTheID(t *testing.T) {
	t.Parallel()
	ledger, err := NewActuationLedger(NewMemoryTaskKV())
	if err != nil {
		t.Fatalf("NewActuationLedger: %v", err)
	}
	ctx := context.Background()
	first, err := ledger.Record(ctx, testActuationRecord(actuationTenant, ActuationRelocated))
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	again := testActuationRecord(actuationTenant, ActuationRelocated)
	again.Detail = "second"
	repeat, err := ledger.Record(ctx, again)
	if err != nil || repeat.ID != first.ID || repeat.Detail != "" {
		t.Fatalf("repeat = %+v, %v; want the first record", repeat, err)
	}
	failed, err := ledger.Record(ctx, testActuationRecord(actuationTenant, ActuationRelocateFailed))
	if err != nil || failed.ID == first.ID {
		t.Fatalf("failed = %+v, %v; want a distinct id", failed, err)
	}
	if _, err := ledger.Record(ctx, testActuationRecord("tenant-b", ActuationRelocated)); err != nil {
		t.Fatalf("Record tenant-b: %v", err)
	}
	all, err := ledger.List(ctx, actuationTenant, nil)
	if err != nil || len(all) != 2 {
		t.Fatalf("List = %+v, %v; want two records, none of tenant-b", all, err)
	}
	only, err := ledger.List(ctx, actuationTenant, &ActuationFilter{Outcome: ActuationRelocateFailed})
	if err != nil || len(only) != 1 || only[0].ID != failed.ID {
		t.Fatalf("filtered List = %+v, %v", only, err)
	}
	if _, err := ledger.List(ctx, actuationTenant, &ActuationFilter{Outcome: "teleported"}); !errors.Is(err, ErrActuationInvalid) {
		t.Fatalf("unknown outcome filter = %v", err)
	}
}

func TestActuationLedger_RefusesIncompleteAndIncoherentRecords(t *testing.T) {
	t.Parallel()
	kv := NewMemoryTaskKV()
	ledger, err := NewActuationLedger(kv)
	if err != nil {
		t.Fatalf("NewActuationLedger: %v", err)
	}
	ctx := context.Background()
	for name, mutate := range map[string]func(*ActuationRecord){
		"no work":       func(r *ActuationRecord) { r.WorkID = "" },
		"no to":         func(r *ActuationRecord) { r.To = "" },
		"no generation": func(r *ActuationRecord) { r.SpecGeneration = 0 },
		"bad outcome":   func(r *ActuationRecord) { r.Outcome = "teleported" },
	} {
		rec := testActuationRecord(actuationTenant, ActuationRelocated)
		mutate(rec)
		if _, err := ledger.Record(ctx, rec); !errors.Is(err, ErrActuationInvalid) {
			t.Fatalf("%s: Record = %v, want ErrActuationInvalid", name, err)
		}
	}
	if _, err := ledger.Record(ctx, nil); !errors.Is(err, ErrActuationInvalid) {
		t.Fatalf("Record(nil) = %v", err)
	}
	stored, err := ledger.Record(ctx, testActuationRecord(actuationTenant, ActuationRelocated))
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	// Rewrite the stored body so it no longer hashes to its key.
	key, err := entityKey(actuationKeyspace, actuationTenant, "id", stored.ID)
	if err != nil {
		t.Fatalf("entityKey: %v", err)
	}
	forged := `{"id":"` + stored.ID + `","tenant_id":"tenant-a","spec_name":"reviews","spec_generation":1,"role":"review","work_id":"s3","from":"h3","to":"h9","outcome":"relocated"}`
	if err := kv.Put(ctx, key, []byte(forged)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if _, err := ledger.List(ctx, actuationTenant, nil); !errors.Is(err, ErrActuationIncoherent) {
		t.Fatalf("List over a forged record = %v, want ErrActuationIncoherent", err)
	}
	if _, err := ledger.Record(ctx, testActuationRecord(actuationTenant, ActuationRelocated)); !errors.Is(err, ErrActuationIncoherent) {
		t.Fatalf("Record over a forged record = %v, want ErrActuationIncoherent", err)
	}
	if _, err := NewActuationLedger(&consentplainKV{KVStore: NewMemoryTaskKV()}); !errors.Is(err, ErrPlacementStoreUnguarded) {
		t.Fatalf("unguarded ledger = %v", err)
	}
}

func TestPlacementReconciler_SweepsActuatingSpecsOnly(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	f.declare(t, reviewsOnH1H2(true))
	f.declare(t, &PlacementSpec{Name: "watch-only", Role: "review", Hosts: []string{"h1"}})
	reconciler, err := NewPlacementReconciler(f.specs, f.reporter, f.actuator(t, ActuatorConfig{}))
	if err != nil {
		t.Fatalf("NewPlacementReconciler: %v", err)
	}
	results, err := reconciler.Sweep(context.Background(), actuationTenant)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if len(results) != 1 || results[0].Spec != "reviews" || len(f.relocator.moves) != 1 {
		t.Fatalf("results = %+v, moves = %+v", results, f.relocator.moves)
	}
	if _, err := NewPlacementReconciler(f.specs, nil, nil); !errors.Is(err, ErrPlacementReconcilerNil) {
		t.Fatalf("incomplete reconciler = %v", err)
	}
}

func TestPlacementReconciler_OneFailingSpecDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()
	f := newActuationFixture(t, roleWork("review", "s3", "h3"))
	f.declare(t, &PlacementSpec{Name: "a-batch", Role: "batch", Hosts: []string{"h1"}, Actuate: true})
	f.declare(t, reviewsOnH1H2(true))
	reconciler, err := NewPlacementReconciler(f.specs, f.reporter, f.actuator(t, ActuatorConfig{}))
	if err != nil {
		t.Fatalf("NewPlacementReconciler: %v", err)
	}
	results, err := reconciler.Sweep(context.Background(), actuationTenant)
	if err == nil || !strings.Contains(err.Error(), `"a-batch"`) {
		t.Fatalf("Sweep error = %v, want the failing spec named", err)
	}
	if len(results) != 1 || results[0].Spec != "reviews" || len(f.relocator.moves) != 1 {
		t.Fatalf("results = %+v, moves = %+v; want reviews still actuated", results, f.relocator.moves)
	}
}
