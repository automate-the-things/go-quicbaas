// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

// fakeAdmission refuses the hosts in refuse and admits the rest.
type fakeAdmission struct {
	mu     sync.Mutex
	refuse map[string]error
	calls  []string
}

func (f *fakeAdmission) AdmitPlacement(_ context.Context, _, host string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, host)
	return f.refuse[host]
}

// fakeRelocator returns errs in order, then nil.
type fakeRelocator struct {
	mu    sync.Mutex
	errs  []error
	moves []PlacementMove
}

func (f *fakeRelocator) Relocate(_ context.Context, move PlacementMove) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moves = append(f.moves, move)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return err
	}
	return nil
}

func (f *fakeRelocator) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.moves)
}

// raiseErrConsent fails every Raise.
type raiseErrConsent struct {
	ConsentLedger
	err error
}

func (c *raiseErrConsent) Raise(context.Context, string, ConsentMove) (*PlacementConsentRequest, error) {
	return nil, c.err
}

// recordErrLedger fails every Record.
type recordErrLedger struct {
	ActuationLedger
	err error
}

func (l *recordErrLedger) Record(context.Context, ActuationRecord) (*ActuationRecord, bool, error) {
	return nil, false, l.err
}

type actuatorFixture struct {
	actuator  *PlacementActuator
	ledger    ActuationLedger
	consent   ConsentLedger
	admission *fakeAdmission
	relocator *fakeRelocator
}

func newActuatorFixture(t *testing.T) *actuatorFixture {
	t.Helper()
	ledger, _ := newTestActuationLedger(t)
	consent, _ := newTestConsentLedger(t)
	f := &actuatorFixture{ledger: ledger, consent: consent, admission: &fakeAdmission{}, relocator: &fakeRelocator{}}
	f.rebuild(t)
	return f
}

func (f *actuatorFixture) rebuild(t *testing.T) {
	t.Helper()
	a, err := NewPlacementActuator(f.ledger, f.consent, f.admission, f.relocator)
	if err != nil {
		t.Fatalf("NewPlacementActuator: %v", err)
	}
	f.actuator = a
}

func relocateFinding(work, from string, to ...string) DriftFinding {
	return DriftFinding{
		Kind: DriftHostNotAdmitted, Field: "hosts", Host: from, WorkID: work,
		Remedy: DriftRemedy{Action: DriftRemedyRelocate, From: from, Destinations: to},
	}
}

func testDriftReport(disposition PlacementDisposition, role string, findings ...DriftFinding) *DriftReport {
	return &DriftReport{
		TenantID: actuationTenant, Spec: "ci-runners", Role: role, Generation: 3,
		Disposition: disposition, ObservedWork: len(findings), AdmissibleHosts: []string{"host-b", "host-c"},
		Findings: findings,
	}
}

func TestPlacementActuator_NewRefusesANilPort(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestActuationLedger(t)
	consent, _ := newTestConsentLedger(t)
	adm, rel := &fakeAdmission{}, &fakeRelocator{}
	for name, build := range map[string]func() (*PlacementActuator, error){
		"ledger":    func() (*PlacementActuator, error) { return NewPlacementActuator(nil, consent, adm, rel) },
		"consent":   func() (*PlacementActuator, error) { return NewPlacementActuator(ledger, nil, adm, rel) },
		"admission": func() (*PlacementActuator, error) { return NewPlacementActuator(ledger, consent, nil, rel) },
		"relocator": func() (*PlacementActuator, error) { return NewPlacementActuator(ledger, consent, adm, nil) },
	} {
		if a, err := build(); err == nil || a != nil {
			t.Fatalf("nil %s: NewPlacementActuator = %v, %v; want refusal", name, a, err)
		}
	}
}

func TestPlacementActuator_RefusesANilOrTenantlessReport(t *testing.T) {
	t.Parallel()
	f := newActuatorFixture(t)
	ctx := context.Background()

	if _, err := f.actuator.Actuate(ctx, nil); !errors.Is(err, ErrActuationRefused) {
		t.Fatalf("nil report: %v", err)
	}
	report := testDriftReport(PlacementAutomatic, "ci", relocateFinding("w1", "host-a", "host-b"))
	report.TenantID = ""
	if _, err := f.actuator.Actuate(ctx, report); !errors.Is(err, ErrActuationRefused) {
		t.Fatalf("tenantless report: %v", err)
	}
	if f.relocator.count() != 0 || len(f.admission.calls) != 0 {
		t.Fatal("a refused report reached a port")
	}
}

func TestPlacementActuator_DispositionPartition(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("forbidden does nothing", func(t *testing.T) {
		f := newActuatorFixture(t)
		res, err := f.actuator.Actuate(ctx, testDriftReport(PlacementForbidden, "ci", relocateFinding("w1", "host-a", "host-b")))
		if err != nil {
			t.Fatalf("Actuate: %v", err)
		}
		if len(res.Relocated)+len(res.Failed)+len(res.AdmissionRefused)+len(res.AwaitingConsent)+len(res.Unactionable) != 0 {
			t.Fatalf("forbidden result not empty: %+v", res)
		}
		if f.relocator.count() != 0 || len(f.admission.calls) != 0 {
			t.Fatal("forbidden reached a port")
		}
	})

	t.Run("unclassified refuses and calls nothing", func(t *testing.T) {
		f := newActuatorFixture(t)
		_, err := f.actuator.Actuate(ctx, testDriftReport(PlacementUnclassified, "mystery", relocateFinding("w1", "host-a", "host-b")))
		if !errors.Is(err, ErrActuationRefused) {
			t.Fatalf("Actuate = %v, want ErrActuationRefused", err)
		}
		if f.relocator.count() != 0 || len(f.admission.calls) != 0 {
			t.Fatal("unclassified reached a port")
		}
		if reqs, _ := f.consent.List(ctx, actuationTenant, ""); len(reqs) != 0 {
			t.Fatal("unclassified raised consent")
		}
		if recs, _ := f.ledger.List(ctx, actuationTenant); len(recs) != 0 {
			t.Fatal("unclassified wrote a record")
		}
	})

	t.Run("automatic admits, relocates and records", func(t *testing.T) {
		f := newActuatorFixture(t)
		res, err := f.actuator.Actuate(ctx, testDriftReport(PlacementAutomatic, "ci",
			relocateFinding("w1", "host-a", "host-b", "host-c"),
			DriftFinding{Kind: DriftNoAdmissibleHost, Remedy: DriftRemedy{Action: DriftRemedyNoCandidate, From: "host-a"}, WorkID: "w2"},
			DriftFinding{Kind: DriftHostCountExceeded, Remedy: DriftRemedy{Action: DriftRemedyOperatorDecision}},
			relocateFinding("", "host-a", "host-b"),
		))
		if err != nil {
			t.Fatalf("Actuate: %v", err)
		}
		if len(res.Relocated) != 1 || len(res.Unactionable) != 3 || len(res.AwaitingConsent) != 0 {
			t.Fatalf("result = %+v", res)
		}
		if f.relocator.count() != 1 {
			t.Fatalf("relocator called %d times, want 1", f.relocator.count())
		}
		want := PlacementMove{TenantID: actuationTenant, SpecName: "ci-runners", SpecGeneration: 3, Role: "ci", WorkID: "w1", FromHost: "host-a", ToHost: "host-b"}
		if f.relocator.moves[0] != want {
			t.Fatalf("move = %+v, want %+v", f.relocator.moves[0], want)
		}
		if len(f.admission.calls) != 1 || f.admission.calls[0] != "host-b" {
			t.Fatalf("admission calls = %v, want the first destination", f.admission.calls)
		}
		recs, err := f.ledger.List(ctx, actuationTenant)
		if err != nil || len(recs) != 1 || recs[0].Outcome != ActuationRelocated || recs[0].FindingKind != DriftHostNotAdmitted {
			t.Fatalf("records = %+v, %v", recs, err)
		}
	})

	t.Run("needs_consent raises and stops", func(t *testing.T) {
		f := newActuatorFixture(t)
		res, err := f.actuator.Actuate(ctx, testDriftReport(PlacementNeedsConsent, "agent", relocateFinding("w1", "host-a", "host-b")))
		if err != nil {
			t.Fatalf("Actuate: %v", err)
		}
		if len(res.AwaitingConsent) != 1 || len(res.Relocated) != 0 {
			t.Fatalf("result = %+v", res)
		}
		if f.relocator.count() != 0 || len(f.admission.calls) != 0 {
			t.Fatal("needs_consent reached the admission or the relocator")
		}
	})
}

func TestPlacementActuator_AdmissionRefusalIsRecordedAndNotMoved(t *testing.T) {
	t.Parallel()
	f := newActuatorFixture(t)
	ctx := context.Background()
	f.admission.refuse = map[string]error{"host-b": errors.New("host-b is draining")}

	res, err := f.actuator.Actuate(ctx, testDriftReport(PlacementAutomatic, "review", relocateFinding("w1", "host-a", "host-b")))
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(res.AdmissionRefused) != 1 || len(res.Relocated) != 0 {
		t.Fatalf("result = %+v", res)
	}
	if f.relocator.count() != 0 {
		t.Fatal("a refused destination was relocated to")
	}
	rec := res.AdmissionRefused[0]
	if rec.Outcome != ActuationAdmissionRefused || rec.ToHost != "host-b" || !strings.Contains(rec.Detail, "draining") {
		t.Fatalf("record = %+v", rec)
	}
	if _, err := f.ledger.Get(ctx, actuationTenant, rec.ID); err != nil {
		t.Fatalf("Get: %v", err)
	}
}

func TestPlacementActuator_FailureThenRetryLeavesTwoRecords(t *testing.T) {
	t.Parallel()
	f := newActuatorFixture(t)
	ctx := context.Background()
	f.relocator.errs = []error{errors.New("relocator unavailable")}
	report := testDriftReport(PlacementAutomatic, "ci", relocateFinding("w1", "host-a", "host-b"))

	res, err := f.actuator.Actuate(ctx, report)
	if err != nil {
		t.Fatalf("first Actuate: %v", err)
	}
	if len(res.Failed) != 1 || res.Failed[0].Detail != "relocator unavailable" {
		t.Fatalf("first result = %+v", res)
	}
	res, err = f.actuator.Actuate(ctx, report)
	if err != nil {
		t.Fatalf("retry Actuate: %v", err)
	}
	if len(res.Relocated) != 1 {
		t.Fatalf("retry result = %+v", res)
	}
	recs, err := f.ledger.List(ctx, actuationTenant)
	if err != nil || len(recs) != 2 {
		t.Fatalf("records = %d, %v; want 2", len(recs), err)
	}
	outcomes := map[ActuationOutcome]bool{}
	for _, r := range recs {
		outcomes[r.Outcome] = true
	}
	if !outcomes[ActuationFailed] || !outcomes[ActuationRelocated] {
		t.Fatalf("outcomes = %v, want failed and relocated", outcomes)
	}
}

func TestPlacementActuator_ConsentIsNeverRelocatedEvenWhenGranted(t *testing.T) {
	t.Parallel()
	f := newActuatorFixture(t)
	ctx := context.Background()
	report := testDriftReport(PlacementNeedsConsent, "agent", relocateFinding("w1", "host-a", "host-b"))

	res, err := f.actuator.Actuate(ctx, report)
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(res.AwaitingConsent) != 1 {
		t.Fatalf("result = %+v", res)
	}
	req := res.AwaitingConsent[0]
	wantMove := ConsentMove{SpecName: "ci-runners", SpecGeneration: 3, Class: "agent", WorkID: "w1", SourceHost: "host-a"}
	if req.Move != wantMove || req.State != ConsentPending {
		t.Fatalf("request = %+v", req)
	}
	if _, err := f.consent.Answer(ctx, actuationTenant, req.ID, ConsentAnswer{State: ConsentGranted, By: "operator"}); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	res, err = f.actuator.Actuate(ctx, report)
	if err != nil {
		t.Fatalf("Actuate after grant: %v", err)
	}
	if len(res.AwaitingConsent) != 1 || res.AwaitingConsent[0].State != ConsentGranted || len(res.Relocated) != 0 {
		t.Fatalf("result after grant = %+v", res)
	}
	if f.relocator.count() != 0 {
		t.Fatal("a granted custody move was relocated")
	}
	reqs, err := f.consent.List(ctx, actuationTenant, "")
	if err != nil || len(reqs) != 1 {
		t.Fatalf("consent requests = %d, %v; want 1", len(reqs), err)
	}
	if recs, _ := f.ledger.List(ctx, actuationTenant); len(recs) != 0 {
		t.Fatal("a consent move wrote an actuation record")
	}
}

func TestPlacementActuator_ErroringConsentLedgerFailsTheActuation(t *testing.T) {
	t.Parallel()
	f := newActuatorFixture(t)
	ctx := context.Background()
	f.consent = &raiseErrConsent{ConsentLedger: f.consent, err: errors.New("ledger unreadable")}
	f.rebuild(t)

	res, err := f.actuator.Actuate(ctx, testDriftReport(PlacementNeedsConsent, "agent", relocateFinding("w1", "host-a", "host-b")))
	if err == nil || res != nil {
		t.Fatalf("Actuate = %+v, %v; want an error", res, err)
	}
	if !strings.Contains(err.Error(), "ledger unreadable") {
		t.Fatalf("error = %v", err)
	}
	if f.relocator.count() != 0 {
		t.Fatal("an unreadable consent ledger let a move through")
	}
}

func TestPlacementActuator_RecordWriteErrorFailsAfterTheMove(t *testing.T) {
	t.Parallel()
	f := newActuatorFixture(t)
	ctx := context.Background()
	f.ledger = &recordErrLedger{ActuationLedger: f.ledger, err: errors.New("store down")}
	f.rebuild(t)

	res, err := f.actuator.Actuate(ctx, testDriftReport(PlacementAutomatic, "ci", relocateFinding("w1", "host-a", "host-b")))
	if err == nil || res != nil {
		t.Fatalf("Actuate = %+v, %v; want an error", res, err)
	}
	if f.relocator.count() != 1 {
		t.Fatalf("relocator called %d times, want the move attempted once", f.relocator.count())
	}
	for _, want := range []string{"w1", "host-a", "host-b", "relocated", "store down"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %q", err, want)
		}
	}
}
