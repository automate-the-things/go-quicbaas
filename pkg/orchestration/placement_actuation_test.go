// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

const actuationTenant = "tenant-a"

// fakeAdmission refuses the hosts in refuse and records every host asked.
type fakeAdmission struct {
	refuse map[string]bool
	err    error
	asked  []string
}

func (f *fakeAdmission) AdmitPlacement(_ context.Context, _, _, host string) (*FleetNodeRefusal, error) {
	f.asked = append(f.asked, host)
	if f.err != nil {
		return nil, f.err
	}
	if f.refuse[host] {
		return &FleetNodeRefusal{Host: host, Reason: FleetAdmissionNoRoom, Detail: "full"}, nil
	}
	return nil, nil
}

// fakeRelocator returns errs in order (nil once they run out) and records
// every order.
type fakeRelocator struct {
	errs   []error
	orders []RelocationOrder
}

func (f *fakeRelocator) Relocate(_ context.Context, order RelocationOrder) error {
	f.orders = append(f.orders, order)
	if len(f.errs) == 0 {
		return nil
	}
	err := f.errs[0]
	f.errs = f.errs[1:]
	return err
}

// actuationFixture is one tenant's spec store, consent and actuation
// ledgers, admission and relocator, with a reporter over a fixed fleet.
type actuationFixture struct {
	specs     PlacementStore
	consent   ConsentLedger
	consentKV *consentKV
	ledger    ActuationLedger
	ledgerKV  *consentKV
	admission *fakeAdmission
	relocator *fakeRelocator
	work      *staticPlacementWork
	reporter  *DriftReporter
	actuator  *Actuator
}

func newActuationFixture(t *testing.T, custody bool, running ...PlacementWork) *actuationFixture {
	t.Helper()
	f := &actuationFixture{
		specs:     newTestPlacementStore(t),
		admission: &fakeAdmission{refuse: map[string]bool{}},
		relocator: &fakeRelocator{},
		work:      &staticPlacementWork{work: running},
	}
	f.consent, f.consentKV = newTestConsentLedger(t)
	f.ledgerKV = &consentKV{KVStore: NewMemoryTaskKV()}
	ledger, err := NewActuationLedger(f.ledgerKV)
	if err != nil {
		t.Fatalf("NewActuationLedger: %v", err)
	}
	f.ledger = ledger
	f.reporter, err = NewDriftReporter(f.specs, &staticPlacementInventory{hosts: driftFleet()}, f.work)
	if err != nil {
		t.Fatalf("NewDriftReporter: %v", err)
	}
	f.actuator, err = NewActuator(ActuatorConfig{
		Specs: f.specs, Consent: f.consent, Ledger: f.ledger,
		Admission: f.admission, Relocator: f.relocator, CustodyMoves: custody,
	})
	if err != nil {
		t.Fatalf("NewActuator: %v", err)
	}
	return f
}

func (f *actuationFixture) declare(t *testing.T, spec *PlacementSpec) *PlacementSpec {
	t.Helper()
	stored, err := f.specs.DeclarePlacement(context.Background(), actuationTenant, spec)
	if err != nil {
		t.Fatalf("declare %q: %v", spec.Name, err)
	}
	return stored
}

func (f *actuationFixture) report(t *testing.T, name string) *DriftReport {
	t.Helper()
	report, err := f.reporter.ReportDrift(context.Background(), actuationTenant, name)
	if err != nil {
		t.Fatalf("ReportDrift %q: %v", name, err)
	}
	return report
}

func (f *actuationFixture) actuate(t *testing.T, name string) *ActuationResult {
	t.Helper()
	result, err := f.actuator.Actuate(context.Background(), f.report(t, name))
	if err != nil {
		t.Fatalf("Actuate %q: %v", name, err)
	}
	return result
}

func (f *actuationFixture) records(t *testing.T) []*ActuationRecord {
	t.Helper()
	records, err := f.ledger.List(context.Background(), actuationTenant, nil)
	if err != nil {
		t.Fatalf("List actuations: %v", err)
	}
	return records
}

func roleWork(role, id, host string) PlacementWork {
	return PlacementWork{TenantID: actuationTenant, ID: id, Role: role, Host: host}
}

// reviewsOffH3 places reviews on h1 and h2; work on h3 drifts.
func reviewsOffH3() *PlacementSpec {
	return &PlacementSpec{Name: "reviews", Role: "review", Hosts: []string{"h1", "h2"}, Actuate: true}
}

func outcomes(records []*ActuationRecord) []string {
	var got []string
	for _, r := range records {
		got = append(got, string(r.Outcome)+"->"+r.To)
	}
	return got
}

func TestNewPlacementActuator_RefusesAMissingPort(t *testing.T) {
	t.Parallel()

	f := newActuationFixture(t, false)
	full := ActuatorConfig{Specs: f.specs, Consent: f.consent, Ledger: f.ledger, Admission: f.admission, Relocator: f.relocator}
	for name, mutate := range map[string]func(*ActuatorConfig){
		"specs":     func(c *ActuatorConfig) { c.Specs = nil },
		"consent":   func(c *ActuatorConfig) { c.Consent = nil },
		"ledger":    func(c *ActuatorConfig) { c.Ledger = nil },
		"admission": func(c *ActuatorConfig) { c.Admission = nil },
		"relocator": func(c *ActuatorConfig) { c.Relocator = nil },
	} {
		cfg := full
		mutate(&cfg)
		if _, err := NewActuator(cfg); !errors.Is(err, ErrActuatorIncomplete) {
			t.Fatalf("without %s: err = %v, want ErrActuatorIncomplete", name, err)
		}
	}
}

func TestPlacementActuator_DispositionPartition(t *testing.T) {
	t.Parallel()

	t.Run("forbidden moves nothing", func(t *testing.T) {
		t.Parallel()
		f := newActuationFixture(t, true, roleWork("review", "s3", "h3"))
		spec := reviewsOffH3()
		spec.Actuate = false
		f.declare(t, spec)
		result := f.actuate(t, "reviews")
		if result.Disposition != PlacementForbidden || len(result.Records) != 0 || len(f.relocator.orders) != 0 || len(f.admission.asked) != 0 {
			t.Fatalf("result = %+v, orders = %v: a forbidden spec must move nothing", result, f.relocator.orders)
		}
	})

	t.Run("automatic moves", func(t *testing.T) {
		t.Parallel()
		f := newActuationFixture(t, false, roleWork("review", "s3", "h3"))
		f.declare(t, reviewsOffH3())
		result := f.actuate(t, "reviews")
		if len(f.relocator.orders) != 1 || !reflect.DeepEqual(outcomes(result.Records), []string{"moved->h1"}) {
			t.Fatalf("orders = %v, records = %v, want one move to h1", f.relocator.orders, outcomes(result.Records))
		}
	})

	for _, disposition := range []PlacementDisposition{PlacementUnclassified, "bogus", ""} {
		t.Run("refuses "+string(disposition), func(t *testing.T) {
			t.Parallel()
			f := newActuationFixture(t, true, roleWork("review", "s3", "h3"))
			f.declare(t, reviewsOffH3())
			report := f.report(t, "reviews")
			report.Disposition = disposition
			_, err := f.actuator.Actuate(context.Background(), report)
			if !errors.Is(err, ErrActuationRefused) {
				t.Fatalf("err = %v, want ErrActuationRefused", err)
			}
			if len(f.relocator.orders) != 0 || len(f.records(t)) != 0 {
				t.Fatalf("a refused disposition moved or recorded: orders %v", f.relocator.orders)
			}
		})
	}

	t.Run("unclassified role from the store refuses", func(t *testing.T) {
		t.Parallel()
		f := newActuationFixture(t, true, roleWork("batch", "s3", "h3"))
		f.declare(t, &PlacementSpec{Name: "batch", Role: "batch", Hosts: []string{"h1"}, Actuate: true})
		_, err := f.actuator.Actuate(context.Background(), f.report(t, "batch"))
		if !errors.Is(err, ErrActuationRefused) || len(f.relocator.orders) != 0 {
			t.Fatalf("err = %v, orders = %v, want refused and no move", err, f.relocator.orders)
		}
	})
}

func TestPlacementActuator_FungibleMoveOrdersOneMovePerWork(t *testing.T) {
	t.Parallel()

	// s3 on h3 is both outside the hosts and missing gpu: two findings, one
	// move.
	f := newActuationFixture(t, false, roleWork("review", "s3", "h3"), roleWork("review", "s1", "h1"))
	f.declare(t, &PlacementSpec{Name: "reviews", Role: "review", Hosts: []string{"h1", "h2"}, RequiredCapabilities: []string{"gpu"}, Actuate: true})
	result := f.actuate(t, "reviews")
	want := []RelocationOrder{{TenantID: actuationTenant, Spec: "reviews", SpecGeneration: 1, Role: "review", WorkID: "s3", From: "h3", To: "h1"}}
	if !reflect.DeepEqual(f.relocator.orders, want) {
		t.Fatalf("orders = %+v, want %+v", f.relocator.orders, want)
	}
	if len(result.Records) != 1 || result.Records[0].Outcome != ActuationMoved || result.Records[0].Disposition != PlacementAutomatic {
		t.Fatalf("records = %+v, want one automatic move", result.Records)
	}
}

func TestPlacementActuator_AdmissionRefusalIsRecordedNotMoved(t *testing.T) {
	t.Parallel()

	t.Run("next destination is tried", func(t *testing.T) {
		t.Parallel()
		f := newActuationFixture(t, false, roleWork("review", "s3", "h3"))
		f.admission.refuse["h1"] = true
		f.declare(t, reviewsOffH3())
		result := f.actuate(t, "reviews")
		if got := outcomes(result.Records); !reflect.DeepEqual(got, []string{"admission_refused->h1", "moved->h2"}) {
			t.Fatalf("records = %v, want h1 refused then moved to h2", got)
		}
		if len(f.relocator.orders) != 1 || f.relocator.orders[0].To != "h2" {
			t.Fatalf("orders = %+v, want only h2", f.relocator.orders)
		}
		if result.Records[0].Detail == "" {
			t.Fatalf("refusal record carries no detail: %+v", result.Records[0])
		}
	})

	t.Run("every destination refused moves nothing", func(t *testing.T) {
		t.Parallel()
		f := newActuationFixture(t, false, roleWork("review", "s3", "h3"))
		f.admission.refuse["h1"], f.admission.refuse["h2"] = true, true
		f.declare(t, reviewsOffH3())
		result := f.actuate(t, "reviews")
		if len(f.relocator.orders) != 0 {
			t.Fatalf("orders = %+v, want none", f.relocator.orders)
		}
		if got := outcomes(result.Records); !reflect.DeepEqual(got, []string{"admission_refused->h1", "admission_refused->h2"}) {
			t.Fatalf("records = %v, want both refusals", got)
		}
	})

	t.Run("an admission error fails the actuation", func(t *testing.T) {
		t.Parallel()
		f := newActuationFixture(t, false, roleWork("review", "s3", "h3"))
		f.admission.err = errors.New("registry unreachable")
		f.declare(t, reviewsOffH3())
		if _, err := f.actuator.Actuate(context.Background(), f.report(t, "reviews")); err == nil {
			t.Fatal("Actuate succeeded with admission unreadable")
		}
		if len(f.relocator.orders) != 0 || len(f.records(t)) != 0 {
			t.Fatalf("an unknown admission moved or recorded: %+v", f.relocator.orders)
		}
	})
}

func TestPlacementActuator_FailThenSucceedLeavesTwoRecords(t *testing.T) {
	t.Parallel()

	f := newActuationFixture(t, false, roleWork("review", "s3", "h3"))
	f.relocator.errs = []error{errors.New("spawn failed"), nil}
	f.declare(t, reviewsOffH3())

	first := f.actuate(t, "reviews")
	if len(first.Records) != 1 || first.Records[0].Outcome != ActuationFailed || first.Records[0].Detail != "spawn failed" {
		t.Fatalf("first records = %+v, want one failure carrying its cause", first.Records)
	}
	f.actuate(t, "reviews")
	// The work still reads as drifted (the fake moves nothing), so a third
	// sweep repeats the success: it must collapse into the stored record.
	f.actuate(t, "reviews")

	records := f.records(t)
	if got := outcomes(records); len(got) != 2 {
		t.Fatalf("records = %v, want two (failed, moved)", got)
	}
	seen := map[ActuationOutcome]bool{}
	for _, r := range records {
		seen[r.Outcome] = true
	}
	if !seen[ActuationFailed] || !seen[ActuationMoved] || records[0].ID == records[1].ID {
		t.Fatalf("records = %+v, want one failed and one moved with distinct ids", records)
	}
}

func agentSpec() *PlacementSpec {
	return &PlacementSpec{Name: "agents", Role: "agent", Hosts: []string{"h1", "h2"}, Actuate: true}
}

func TestPlacementActuator_ConsentedMoveWithoutAGrantNeverRelocates(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newActuationFixture(t, true, roleWork("agent", "sess-1", "h3"))
	f.declare(t, agentSpec())

	first := f.actuate(t, "agents")
	if len(first.Consents) != 1 || first.Consents[0].State != ConsentPending || len(first.Records) != 0 {
		t.Fatalf("first = %+v, want one pending request and no record", first)
	}
	if len(f.relocator.orders) != 0 || len(f.admission.asked) != 0 {
		t.Fatalf("a move without a grant reached admission %v or the relocator %v", f.admission.asked, f.relocator.orders)
	}
	requestID := first.Consents[0].ID

	// A re-sweep raises the same request, not a second one.
	again := f.actuate(t, "agents")
	if len(again.Consents) != 1 || again.Consents[0].ID != requestID || len(f.relocator.orders) != 0 {
		t.Fatalf("re-sweep = %+v, want the same pending request and no move", again)
	}

	if _, err := f.consent.Answer(ctx, actuationTenant, requestID, ConsentAnswer{State: ConsentGranted, By: "operator"}); err != nil {
		t.Fatalf("grant: %v", err)
	}
	granted := f.actuate(t, "agents")
	if len(f.relocator.orders) != 1 || len(granted.Records) != 1 || granted.Records[0].ConsentRequestID != requestID ||
		granted.Records[0].Disposition != PlacementNeedsConsent {
		t.Fatalf("after grant: orders %v, records %+v, want one move behind request %s", f.relocator.orders, granted.Records, requestID)
	}

	// Editing the spec voids the grant: the next sweep raises a new request
	// and moves nothing.
	spec, err := f.specs.GetPlacement(ctx, actuationTenant, "agents")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	spec.HostCount = 0
	f.declare(t, spec)
	edited := f.actuate(t, "agents")
	if len(f.relocator.orders) != 1 || len(edited.Consents) != 1 || edited.Consents[0].ID == requestID {
		t.Fatalf("after edit: orders %v, consents %+v, want a new request and no further move", f.relocator.orders, edited.Consents)
	}
}

func TestPlacementActuator_RefusedConsentNeverRelocates(t *testing.T) {
	t.Parallel()

	f := newActuationFixture(t, true, roleWork("agent", "sess-1", "h3"))
	f.declare(t, agentSpec())
	first := f.actuate(t, "agents")
	if _, err := f.consent.Answer(context.Background(), actuationTenant, first.Consents[0].ID, ConsentAnswer{State: ConsentRefused, By: "operator"}); err != nil {
		t.Fatalf("refuse: %v", err)
	}
	after := f.actuate(t, "agents")
	if len(f.relocator.orders) != 0 || len(after.Consents) != 1 || after.Consents[0].State != ConsentRefused {
		t.Fatalf("after refusal: orders %v, consents %+v, want the refused request and no move", f.relocator.orders, after.Consents)
	}
}

func TestPlacementActuator_UnreadableConsentLedgerFailsTheActuation(t *testing.T) {
	t.Parallel()

	f := newActuationFixture(t, true, roleWork("agent", "sess-1", "h3"))
	f.declare(t, agentSpec())
	f.consentKV.getErr = errors.New("ledger unreadable")
	if _, err := f.actuator.Actuate(context.Background(), f.report(t, "agents")); err == nil {
		t.Fatal("Actuate succeeded with the consent ledger unreadable")
	}
	if len(f.relocator.orders) != 0 {
		t.Fatalf("an unreadable ledger moved: %+v", f.relocator.orders)
	}
}

func TestPlacementActuator_CustodyWorkIsRecordedNotMovedUntilEnabled(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newActuationFixture(t, false, roleWork("agent", "sess-1", "h3"))
	f.declare(t, agentSpec())
	result := f.actuate(t, "agents")
	if len(f.relocator.orders) != 0 || len(f.admission.asked) != 0 || len(result.Consents) != 0 {
		t.Fatalf("custody off: orders %v, admission %v, consents %+v, want none", f.relocator.orders, f.admission.asked, result.Consents)
	}
	if got := outcomes(result.Records); !reflect.DeepEqual(got, []string{"custody_unavailable->"}) {
		t.Fatalf("records = %v, want one custody_unavailable", got)
	}
	pending, err := f.consent.List(ctx, actuationTenant, "")
	if err != nil || len(pending) != 0 {
		t.Fatalf("consent requests = %+v (err %v), want none raised", pending, err)
	}
}

func TestPlacementActuator_RefusesAStaleOrUnactuatedReport(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for name, edit := range map[string]func(*PlacementSpec){
		"edited":      func(s *PlacementSpec) { s.Hosts = []string{"h1"} },
		"actuate off": func(s *PlacementSpec) { s.Actuate = false },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newActuationFixture(t, false, roleWork("review", "s3", "h3"))
			f.declare(t, reviewsOffH3())
			report := f.report(t, "reviews")
			spec, err := f.specs.GetPlacement(ctx, actuationTenant, "reviews")
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			edit(spec)
			f.declare(t, spec)
			if _, err := f.actuator.Actuate(ctx, report); !errors.Is(err, ErrPlacementSpecStale) {
				t.Fatalf("err = %v, want ErrPlacementSpecStale", err)
			}
			if len(f.relocator.orders) != 0 {
				t.Fatalf("a stale report moved: %+v", f.relocator.orders)
			}
		})
	}

	t.Run("withdrawn", func(t *testing.T) {
		t.Parallel()
		f := newActuationFixture(t, false, roleWork("review", "s3", "h3"))
		f.declare(t, reviewsOffH3())
		report := f.report(t, "reviews")
		if err := f.specs.WithdrawPlacement(ctx, actuationTenant, "reviews"); err != nil {
			t.Fatalf("withdraw: %v", err)
		}
		if _, err := f.actuator.Actuate(ctx, report); !errors.Is(err, ErrPlacementNotFound) || len(f.relocator.orders) != 0 {
			t.Fatalf("err = %v, orders = %v, want not found and no move", err, f.relocator.orders)
		}
	})

	t.Run("incomplete report", func(t *testing.T) {
		t.Parallel()
		f := newActuationFixture(t, false)
		for _, report := range []*DriftReport{nil, {Spec: "reviews", Generation: 1}, {TenantID: actuationTenant, Generation: 1}, {TenantID: actuationTenant, Spec: "reviews"}} {
			if _, err := f.actuator.Actuate(ctx, report); !errors.Is(err, ErrActuationInvalid) {
				t.Fatalf("report %+v: err = %v, want ErrActuationInvalid", report, err)
			}
		}
	})
}

// failingCreateKV refuses every guarded create.
type failingCreateKV struct {
	interfaces.KVStore
}

func (k *failingCreateKV) PutIfAbsent(context.Context, string, []byte) (bool, error) {
	return false, errors.New("disk full")
}

func TestPlacementActuator_UnwritableLedgerFailsTheActuation(t *testing.T) {
	t.Parallel()

	f := newActuationFixture(t, false, roleWork("review", "s3", "h3"))
	ledger, err := NewActuationLedger(&failingCreateKV{KVStore: NewMemoryTaskKV()})
	if err != nil {
		t.Fatalf("NewActuationLedger: %v", err)
	}
	actuator, err := NewActuator(ActuatorConfig{Specs: f.specs, Consent: f.consent, Ledger: ledger, Admission: f.admission, Relocator: f.relocator})
	if err != nil {
		t.Fatalf("NewActuator: %v", err)
	}
	f.declare(t, reviewsOffH3())
	if _, err := actuator.Actuate(context.Background(), f.report(t, "reviews")); err == nil {
		t.Fatal("Actuate succeeded with the actuation ledger unwritable")
	}
}

func TestPlacementActuationLedger_RefusesAnUnguardedStore(t *testing.T) {
	t.Parallel()

	if _, err := NewActuationLedger(nil); !errors.Is(err, ErrPlacementStoreUnguarded) {
		t.Fatalf("nil kv: err = %v", err)
	}
	if _, err := NewActuationLedger(&consentplainKV{KVStore: NewMemoryTaskKV()}); !errors.Is(err, ErrPlacementStoreUnguarded) {
		t.Fatalf("plain kv: err = %v", err)
	}
}

func testActuationRecord() *ActuationRecord {
	return &ActuationRecord{
		TenantID: actuationTenant, Spec: "reviews", SpecGeneration: 1, Role: "review",
		Disposition: PlacementAutomatic, WorkID: "s3", From: "h3", To: "h1", Outcome: ActuationMoved,
	}
}

func TestPlacementActuationLedger_RefusesAnInvalidRecord(t *testing.T) {
	t.Parallel()

	f := newActuationFixture(t, false)
	if _, err := f.ledger.Record(context.Background(), nil); !errors.Is(err, ErrActuationInvalid) {
		t.Fatalf("nil record: err = %v", err)
	}
	for name, mutate := range map[string]func(*ActuationRecord){
		"tenant":     func(r *ActuationRecord) { r.TenantID = "" },
		"spec":       func(r *ActuationRecord) { r.Spec = "" },
		"role":       func(r *ActuationRecord) { r.Role = "" },
		"work":       func(r *ActuationRecord) { r.WorkID = "" },
		"from":       func(r *ActuationRecord) { r.From = "" },
		"generation": func(r *ActuationRecord) { r.SpecGeneration = 0 },
		"outcome":    func(r *ActuationRecord) { r.Outcome = "teleported" },
		"to":         func(r *ActuationRecord) { r.To = "" },
	} {
		rec := testActuationRecord()
		mutate(rec)
		if _, err := f.ledger.Record(context.Background(), rec); !errors.Is(err, ErrActuationInvalid) {
			t.Fatalf("%s: err = %v, want ErrActuationInvalid", name, err)
		}
	}
}

func TestPlacementActuationLedger_ListIsTenantScopedAndFiltered(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newActuationFixture(t, false)
	moved := testActuationRecord()
	refused := testActuationRecord()
	refused.Outcome, refused.To = ActuationAdmissionRefused, "h2"
	other := testActuationRecord()
	other.TenantID = "tenant-b"
	for _, rec := range []*ActuationRecord{moved, refused, other} {
		if _, err := f.ledger.Record(ctx, rec); err != nil {
			t.Fatalf("record: %v", err)
		}
	}
	all, err := f.ledger.List(ctx, actuationTenant, nil)
	if err != nil || len(all) != 2 {
		t.Fatalf("tenant-a list = %v (err %v), want its two records only", outcomes(all), err)
	}
	for _, r := range all {
		if r.TenantID != actuationTenant {
			t.Fatalf("tenant-a list holds %+v", r)
		}
	}
	only, err := f.ledger.List(ctx, actuationTenant, &ActuationFilter{Outcome: ActuationAdmissionRefused})
	if err != nil || !reflect.DeepEqual(outcomes(only), []string{"admission_refused->h2"}) {
		t.Fatalf("filtered = %v (err %v)", outcomes(only), err)
	}
	if _, err := f.ledger.List(ctx, actuationTenant, &ActuationFilter{Outcome: "bogus"}); !errors.Is(err, ErrActuationInvalid) {
		t.Fatalf("unknown outcome filter: err = %v", err)
	}
}

func TestPlacementActuationLedger_RefusesAnIncoherentRecord(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newActuationFixture(t, false)
	stored, err := f.ledger.Record(ctx, testActuationRecord())
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	// Rewrite the stored body to claim another destination under the same
	// id: it no longer hashes to its key.
	forged := *stored
	forged.To = "h9"
	data, err := json.Marshal(&forged)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	key, err := entityKey(actuationKeyspace, actuationTenant, "record_id", stored.ID)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	if err := f.ledgerKV.Put(ctx, key, data); err != nil {
		t.Fatalf("put: %v", err)
	}
	if _, err := f.ledger.List(ctx, actuationTenant, nil); !errors.Is(err, ErrActuationIncoherent) {
		t.Fatalf("list over a forged record: err = %v, want ErrActuationIncoherent", err)
	}
	if _, err := f.ledger.Record(ctx, testActuationRecord()); !errors.Is(err, ErrActuationIncoherent) {
		t.Fatalf("repeat over a forged record: err = %v, want ErrActuationIncoherent", err)
	}
}

func TestPlacementReconciler_SweepsActuatedSpecsAndListsFailures(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newActuationFixture(t, false, roleWork("review", "s3", "h3"))
	f.declare(t, reviewsOffH3())
	quiet := reviewsOffH3()
	quiet.Name, quiet.Actuate = "quiet", false
	f.declare(t, quiet)
	f.declare(t, &PlacementSpec{Name: "batch", Role: "batch", Hosts: []string{"h1"}, Actuate: true})

	reconciler, err := NewPlacementReconciler(f.specs, f.reporter, f.actuator)
	if err != nil {
		t.Fatalf("NewPlacementReconciler: %v", err)
	}
	sweep, err := reconciler.Sweep(ctx, actuationTenant)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if len(sweep.Results) != 1 || sweep.Results[0].Spec != "reviews" || len(f.relocator.orders) != 1 {
		t.Fatalf("results = %+v, orders = %v, want reviews actuated once", sweep.Results, f.relocator.orders)
	}
	// "batch" cannot be carried out: listed, and it did not stop
	// "reviews". "quiet" is not actuated and not swept.
	if len(sweep.Failures) != 1 || sweep.Failures[0].Spec != "batch" || sweep.Failures[0].Err == nil {
		t.Fatalf("failures = %+v, want batch refused", sweep.Failures)
	}

	f.work.err = errors.New("sessions unreadable")
	sweep, err = reconciler.Sweep(ctx, actuationTenant)
	if err != nil || len(sweep.Results) != 0 || len(sweep.Failures) != 2 {
		t.Fatalf("sweep over unreadable work = %+v (err %v), want both actuated specs failed", sweep, err)
	}
	if len(f.relocator.orders) != 1 {
		t.Fatalf("an unreadable drift report moved: %v", f.relocator.orders)
	}

	if _, err := NewPlacementReconciler(nil, f.reporter, f.actuator); !errors.Is(err, ErrPlacementReconcilerIncomplete) {
		t.Fatalf("nil specs: err = %v", err)
	}
}
