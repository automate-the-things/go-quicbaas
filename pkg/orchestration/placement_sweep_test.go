// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// listOnlyPlacementStore answers ListPlacements; any other call panics.
type listOnlyPlacementStore struct {
	PlacementStore
	specs []*PlacementSpec
	err   error
	calls int
}

func (s *listOnlyPlacementStore) ListPlacements(context.Context, string) ([]*PlacementSpec, error) {
	s.calls++
	return s.specs, s.err
}

type sweepDriftAnswer struct {
	report *DriftReport
	err    error
}

// fakeDriftSource answers ReportDrift from a table by spec name.
type fakeDriftSource struct {
	mu      sync.Mutex
	answers map[string]sweepDriftAnswer
	calls   []string
}

func (d *fakeDriftSource) ReportDrift(_ context.Context, _, name string) (*DriftReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, name)
	a, ok := d.answers[name]
	if !ok {
		return nil, errors.New("no answer for " + name)
	}
	return a.report, a.err
}

// recordingActuation records the reports it is given.
type recordingActuation struct {
	errs  map[string]error
	specs []string
}

func (a *recordingActuation) Actuate(_ context.Context, report *DriftReport) (*ActuationResult, error) {
	a.specs = append(a.specs, report.Spec)
	if err := a.errs[report.Spec]; err != nil {
		return nil, err
	}
	return &ActuationResult{TenantID: report.TenantID, Spec: report.Spec}, nil
}

func sweepSpecs(names ...string) []*PlacementSpec {
	specs := make([]*PlacementSpec, 0, len(names))
	for _, name := range names {
		specs = append(specs, &PlacementSpec{TenantID: actuationTenant, Name: name, Actuate: true})
	}
	return specs
}

func sweepReport(name string, disposition PlacementDisposition, role string, findings ...DriftFinding) *DriftReport {
	report := testDriftReport(disposition, role, findings...)
	report.Spec = name
	return report
}

func leaderIs(v bool) func() bool { return func() bool { return v } }

func newTestSweep(t *testing.T, store PlacementStore, drift PlacementDriftSource, act PlacementActuation, leader bool) *PlacementSweep {
	t.Helper()
	s, err := NewPlacementSweep(store, drift, act, leaderIs(leader))
	if err != nil {
		t.Fatalf("NewPlacementSweep: %v", err)
	}
	return s
}

func TestPlacementSweep_NewRefusesANilArgument(t *testing.T) {
	t.Parallel()
	store, drift, act := &listOnlyPlacementStore{}, &fakeDriftSource{}, &recordingActuation{}
	if _, err := NewPlacementSweep(nil, drift, act, leaderIs(true)); err == nil {
		t.Fatal("nil store accepted")
	}
	if _, err := NewPlacementSweep(store, nil, act, leaderIs(true)); err == nil {
		t.Fatal("nil drift accepted")
	}
	if _, err := NewPlacementSweep(store, drift, nil, leaderIs(true)); err == nil {
		t.Fatal("nil actuator accepted")
	}
	if _, err := NewPlacementSweep(store, drift, act, nil); err == nil {
		t.Fatal("nil leader accepted")
	}
	s := newTestSweep(t, store, drift, act, true)
	if _, err := s.SweepTenant(context.Background(), ""); err == nil {
		t.Fatal("empty tenant accepted")
	}
}

func TestPlacementSweep_NotLeaderDoesNothing(t *testing.T) {
	t.Parallel()
	store := &listOnlyPlacementStore{specs: sweepSpecs("a")}
	drift := &fakeDriftSource{}
	act := &recordingActuation{}
	result, err := newTestSweep(t, store, drift, act, false).SweepTenant(context.Background(), actuationTenant)
	if err != nil || !result.NotLeader || len(result.Specs) != 0 {
		t.Fatalf("SweepTenant = %+v, %v; want NotLeader and nothing else", result, err)
	}
	if store.calls != 0 || len(drift.calls) != 0 || len(act.specs) != 0 {
		t.Fatalf("not leader read or acted: list %d drift %v actuate %v", store.calls, drift.calls, act.specs)
	}
}

func TestPlacementSweep_UnobservedRoleIsSkipped(t *testing.T) {
	t.Parallel()
	store := &listOnlyPlacementStore{specs: sweepSpecs("ci")}
	drift := &fakeDriftSource{answers: map[string]sweepDriftAnswer{
		"ci": {err: &PlacementRoleUnobservedError{Role: "ci"}},
	}}
	act := &recordingActuation{}
	result, err := newTestSweep(t, store, drift, act, true).SweepTenant(context.Background(), actuationTenant)
	if err != nil {
		t.Fatalf("SweepTenant = %v, want an unobserved role not to be an error", err)
	}
	if len(result.Specs) != 1 || !result.Specs[0].Unobserved || len(act.specs) != 0 {
		t.Fatalf("result = %+v actuated %v, want ci unobserved and not actuated", result.Specs, act.specs)
	}
}

func TestPlacementSweep_CleanReportIsNotActuated(t *testing.T) {
	t.Parallel()
	store := &listOnlyPlacementStore{specs: sweepSpecs("clean")}
	drift := &fakeDriftSource{answers: map[string]sweepDriftAnswer{
		"clean": {report: sweepReport("clean", PlacementAutomatic, "ci")},
	}}
	act := &recordingActuation{}
	result, err := newTestSweep(t, store, drift, act, true).SweepTenant(context.Background(), actuationTenant)
	if err != nil || len(result.Specs) != 1 || !result.Specs[0].Clean || len(act.specs) != 0 {
		t.Fatalf("SweepTenant = %+v, %v actuated %v; want clean and not actuated", result, err, act.specs)
	}
}

func TestPlacementSweep_OneFailingSpecDoesNotStopTheNext(t *testing.T) {
	t.Parallel()
	finding := relocateFinding("w1", "host-a", "host-b")
	store := &listOnlyPlacementStore{specs: sweepSpecs("a-drift-fails", "b-actuate-fails", "c-ok")}
	drift := &fakeDriftSource{answers: map[string]sweepDriftAnswer{
		"a-drift-fails":   {err: errors.New("inventory down")},
		"b-actuate-fails": {report: sweepReport("b-actuate-fails", PlacementAutomatic, "ci", finding)},
		"c-ok":            {report: sweepReport("c-ok", PlacementAutomatic, "ci", finding)},
	}}
	act := &recordingActuation{errs: map[string]error{"b-actuate-fails": errors.New("ledger down")}}
	result, err := newTestSweep(t, store, drift, act, true).SweepTenant(context.Background(), actuationTenant)
	if err == nil {
		t.Fatal("SweepTenant = nil error, want the failing specs joined")
	}
	for _, want := range []string{`"a-drift-fails"`, "inventory down", `"b-actuate-fails"`, "ledger down"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %s", err, want)
		}
	}
	if strings.Contains(err.Error(), "c-ok") {
		t.Fatalf("error %q names the spec that succeeded", err)
	}
	if len(result.Specs) != 3 {
		t.Fatalf("specs = %+v, want all three", result.Specs)
	}
	for i, want := range []string{"a-drift-fails", "b-actuate-fails", "c-ok"} {
		if result.Specs[i].Spec != want {
			t.Fatalf("spec %d = %q, want %q (name order)", i, result.Specs[i].Spec, want)
		}
	}
	if result.Specs[2].Err != nil || result.Specs[2].Result == nil {
		t.Fatalf("c-ok = %+v, want actuated", result.Specs[2])
	}
}

func TestPlacementSweep_ListErrorFailsTheSweep(t *testing.T) {
	t.Parallel()
	boom := errors.New("store down")
	drift := &fakeDriftSource{}
	result, err := newTestSweep(t, &listOnlyPlacementStore{err: boom}, drift, &recordingActuation{}, true).
		SweepTenant(context.Background(), actuationTenant)
	if !errors.Is(err, boom) || result != nil || len(drift.calls) != 0 {
		t.Fatalf("SweepTenant = %+v, %v; want the list error and nothing run", result, err)
	}
}

// realSweep is a sweep over a real actuator, real ledgers and a real
// FleetPlacementAdmission whose fleet has a healthy host-b.
func realSweep(t *testing.T, drift PlacementDriftSource, specs ...string) (*PlacementSweep, *fakeRelocator) {
	t.Helper()
	now := time.Now()
	registry := &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{
		actuationTenant: {admissionNode(actuationTenant, "n1", "host-b", 4, now)},
	}}
	admission := newTestPlacementAdmission(t, registry, staticLoad{}, now)
	ledger, _ := newTestActuationLedger(t)
	consent, _ := newTestConsentLedger(t)
	relocator := &fakeRelocator{}
	actuator, err := NewPlacementActuator(ledger, consent, admission, relocator)
	if err != nil {
		t.Fatalf("NewPlacementActuator: %v", err)
	}
	return newTestSweep(t, &listOnlyPlacementStore{specs: sweepSpecs(specs...)}, drift, actuator, true), relocator
}

func TestPlacementSweep_AnAutomaticFindingReachesTheRelocator(t *testing.T) {
	t.Parallel()
	drift := &fakeDriftSource{answers: map[string]sweepDriftAnswer{
		"ci-runners": {report: sweepReport("ci-runners", PlacementAutomatic, "ci", relocateFinding("w1", "host-a", "host-b"))},
	}}
	sweep, relocator := realSweep(t, drift, "ci-runners")
	result, err := sweep.SweepTenant(context.Background(), actuationTenant)
	if err != nil {
		t.Fatalf("SweepTenant: %v", err)
	}
	if len(relocator.moves) != 1 || relocator.moves[0].WorkID != "w1" || relocator.moves[0].ToHost != "host-b" {
		t.Fatalf("moves = %+v, want w1 to host-b", relocator.moves)
	}
	acted := result.Specs[0].Result
	if acted == nil || len(acted.Relocated) != 1 || len(acted.AdmissionRefused) != 0 {
		t.Fatalf("result = %+v, want one relocated record", acted)
	}
}

func TestPlacementSweep_AnUnadmittedDestinationIsNotMoved(t *testing.T) {
	t.Parallel()
	drift := &fakeDriftSource{answers: map[string]sweepDriftAnswer{
		"ci-runners": {report: sweepReport("ci-runners", PlacementAutomatic, "ci", relocateFinding("w1", "host-a", "host-z"))},
	}}
	sweep, relocator := realSweep(t, drift, "ci-runners")
	result, err := sweep.SweepTenant(context.Background(), actuationTenant)
	if err != nil {
		t.Fatalf("SweepTenant: %v", err)
	}
	if len(relocator.moves) != 0 {
		t.Fatalf("moves = %+v, want none to an unregistered host", relocator.moves)
	}
	if acted := result.Specs[0].Result; acted == nil || len(acted.AdmissionRefused) != 1 {
		t.Fatalf("result = %+v, want one admission_refused record", acted)
	}
}

func TestPlacementSweep_AnAgentFindingRaisesConsentAndIsNeverRelocated(t *testing.T) {
	t.Parallel()
	drift := &fakeDriftSource{answers: map[string]sweepDriftAnswer{
		"agents": {report: sweepReport("agents", PlacementNeedsConsent, "agent", relocateFinding("s1", "host-a", "host-b"))},
	}}
	sweep, relocator := realSweep(t, drift, "agents")
	result, err := sweep.SweepTenant(context.Background(), actuationTenant)
	if err != nil {
		t.Fatalf("SweepTenant: %v", err)
	}
	if len(relocator.moves) != 0 {
		t.Fatalf("moves = %+v, want an agent never relocated", relocator.moves)
	}
	acted := result.Specs[0].Result
	if acted == nil || len(acted.AwaitingConsent) != 1 || len(acted.Relocated) != 0 {
		t.Fatalf("result = %+v, want one consent request and no move", acted)
	}
}

// A spec declared without Actuate reports its drift and is never actuated,
// whatever disposition its drift source gives the report.
func TestPlacementSweep_ANonActuatingSpecIsNeverActuated(t *testing.T) {
	t.Parallel()
	store := &listOnlyPlacementStore{specs: []*PlacementSpec{
		{TenantID: actuationTenant, Name: "report-only", Role: "ci"},
	}}
	drift := &fakeDriftSource{answers: map[string]sweepDriftAnswer{
		"report-only": {report: sweepReport("report-only", PlacementAutomatic, "ci", relocateFinding("w1", "host-a", "host-b"))},
	}}
	act := &recordingActuation{}
	result, err := newTestSweep(t, store, drift, act, true).SweepTenant(context.Background(), actuationTenant)
	if err != nil {
		t.Fatalf("SweepTenant: %v", err)
	}
	if len(act.specs) != 0 {
		t.Fatalf("actuated %v; want a non-actuating spec never actuated", act.specs)
	}
	if len(result.Specs) != 1 {
		t.Fatalf("Specs = %+v; want one", result.Specs)
	}
	got := result.Specs[0]
	if !got.ReportOnly || got.Report == nil || got.Result != nil {
		t.Fatalf("spec outcome = %+v; want report-only with its report and no result", got)
	}
}
