// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	stderrors "errors"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
	"time"

	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/jeremyhahn/go-quicbaas/pkg/metrics"
)

// =============================================================================
// The spend axis: a project's and its tenant's own limits (ruling F6)
// =============================================================================

// spendAxisRig is a real scope-spend reader over an in-memory ledger and
// tenant policy store, reporting to a recording auditor.
type spendAxisRig struct {
	ledger   ConsumptionLedger
	tenants  TenantSpendPolicyStore
	auditor  *recordingAuditor
	reader   ScopeSpendReader
	quotaNow time.Time
}

func newSpendAxisRig(t *testing.T) *spendAxisRig {
	t.Helper()
	rig := &spendAxisRig{
		ledger:   NewInMemoryConsumptionLedger(),
		tenants:  NewInMemoryTenantSpendPolicyStore(),
		auditor:  &recordingAuditor{},
		quotaNow: admissionClock,
	}
	reader, err := NewScopeSpendAdmission(NewQuotaAuthority(rig.ledger), rig.tenants,
		WithScopeSpendReporting(rig.auditor, nil))
	if err != nil {
		t.Fatalf("NewScopeSpendAdmission: %v", err)
	}
	rig.reader = reader
	return rig
}

// charge records an unpooled local turn against a project, which the project
// and tenant planes count although no account paid for it.
func (r *spendAxisRig) charge(t *testing.T, projectID, entryID string, tokens int64) {
	t.Helper()
	if err := r.ledger.Record(context.Background(), ConsumptionEntry{
		EntryID: entryID, TenantID: admissionTenant, ProjectID: projectID,
		Engine: "openvino", Model: "qwen3-8b", Outcome: ConsumptionOutcomeSuccess,
		InputTokens: tokens, OccurredAt: r.quotaNow.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("record %s: %v", entryID, err)
	}
}

func dailyTokens(max int64) SpendLimits {
	return SpendLimits{Windows: []QuotaWindow{{Name: "daily", Size: 24 * time.Hour, MaxTokens: max}}}
}

// TestPlan_DefersAProjectOverItsOwnSpendLimit is the issue's verification: a
// spent project defers with its typed reason, and it reaches the audit trail.
func TestPlan_DefersAProjectOverItsOwnSpendLimit(t *testing.T) {
	spendRig := newSpendAxisRig(t)
	spendRig.charge(t, "spent", "e1", 1500)
	rig := newAdmissionRig(t)
	rig.spend = spendRig.reader
	rig.projectWith(t, &Project{ID: "spent", TenantID: admissionTenant, Name: "spent", Autonomous: true,
		Quotas: ProjectQuotas{MaxConcurrency: 5}, Spend: dailyTokens(1000)})
	rig.project(t, admissionTenant, "funded", 5)
	rig.queued(admissionTenant, "spent", 5)
	rig.queued(admissionTenant, "funded", 5)
	deferrals := func() float64 {
		return promtestutil.ToFloat64(metrics.GetMetrics().FactorySpendDeferrals.WithLabelValues(
			admissionTenant, "spent", string(AdmissionAxisProjectSpend), string(QuotaReasonTokenLimit)))
	}
	before := deferrals()

	plan, err := rig.controller(t, 8).Plan(context.Background())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	spent := plan.For(admissionTenant, "spent")
	if !spent.Deferred || spent.DispatchSlots() != 0 || spent.Axis != AdmissionAxisProjectSpend {
		t.Fatalf("spent = %+v, want a deferral on %s with no slots", spent, AdmissionAxisProjectSpend)
	}
	if !spent.RetryAt.Equal(spendRig.quotaNow.Add(23 * time.Hour)) {
		t.Fatalf("RetryAt = %v, want the day's oldest turn ageing out", spent.RetryAt)
	}
	if !strings.Contains(spent.Reason, `"daily"`) || !strings.Contains(spent.Reason, "1500 of 1000 tokens") {
		t.Fatalf("Reason = %q, want the window and its usage named", spent.Reason)
	}
	if funded := plan.For(admissionTenant, "funded"); funded.Deferred || funded.DispatchSlots() != 5 {
		t.Fatalf("a project within its limits is unaffected: %+v", funded)
	}

	events := spendRig.auditor.all()
	if len(events) != 1 || events[0].Action != AuditActionSpendDeferred ||
		events[0].ResourceID != "spent/project_spend/token_limit/daily" {
		t.Fatalf("audit = %+v, want one spend_deferred event naming the project, axis, refusal and window", events)
	}

	// A second sweep over the same state is not a second audit event.
	if _, err := rig.controller(t, 8).Plan(context.Background()); err != nil {
		t.Fatalf("Plan (again): %v", err)
	}
	if got := len(spendRig.auditor.all()); got != 1 {
		t.Fatalf("a deferral that did not change was audited %d times, want once", got)
	}
	if got := deferrals() - before; got != 1 {
		t.Fatalf("the deferral was counted %v times on %s, want once", got, "quicbaas_factory_spend_deferrals_total")
	}
}

// TestPlan_ASpentTenantDefersEveryProject asserts the tenant's own limits,
// measured over every turn it was charged, stop all of its projects.
func TestPlan_ASpentTenantDefersEveryProject(t *testing.T) {
	spendRig := newSpendAxisRig(t)
	spendRig.charge(t, "a", "e1", 600)
	spendRig.charge(t, "b", "e2", 600)
	if err := spendRig.tenants.Put(context.Background(), &TenantSpendPolicy{
		TenantID: admissionTenant,
		Limits:   SpendLimits{Windows: []QuotaWindow{{Name: "monthly", Size: 720 * time.Hour, MaxEquivalentMicros: 1, MaxTokens: 1000}}},
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	rig := newAdmissionRig(t)
	rig.spend = spendRig.reader
	rig.project(t, admissionTenant, "a", 5)
	rig.project(t, admissionTenant, "b", 5)

	plan, err := rig.controller(t, 8).Plan(context.Background())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	for _, id := range []string{"a", "b"} {
		decision := plan.For(admissionTenant, id)
		if !decision.Deferred || decision.Axis != AdmissionAxisTenantSpend {
			t.Fatalf("project %s = %+v, want deferred by the tenant's limit", id, decision)
		}
	}
}

// TestPlan_SpendAxisAloneStillPlans asserts a deployment that declared no
// fleet capacity and pools no accounts still enforces spend limits.
func TestPlan_SpendAxisAloneStillPlans(t *testing.T) {
	spendRig := newSpendAxisRig(t)
	rig := newAdmissionRig(t)
	controller, err := NewAdmissionController(AdmissionControllerConfig{
		Tenants: rig.tenants, Projects: rig.projects, Queue: rig.queue, Leases: rig.leases,
		LeaseTTL: testPollerLeaseTTL, Spend: spendRig.reader,
		Now: func() time.Time { return admissionClock },
	})
	if err != nil {
		t.Fatalf("NewAdmissionController: %v", err)
	}
	plan, err := controller.Plan(context.Background())
	if err != nil || plan == nil {
		t.Fatalf("Plan = (%v, %v), want a plan: the spend axis alone is something to defer on", plan, err)
	}
}

// failingTenantPolicies fails every read.
type failingTenantPolicies struct {
	TenantSpendPolicyStore
	err error
}

func (f *failingTenantPolicies) Get(context.Context, string) (*TenantSpendPolicy, error) {
	return nil, f.err
}

// TestScopeSpendFailsClosed asserts a policy or window that cannot be read is
// an undecidable admission, never an admitted one.
func TestScopeSpendFailsClosed(t *testing.T) {
	boom := stderrors.New("store down")
	project := &Project{ID: "p", TenantID: admissionTenant, Spend: dailyTokens(10)}

	reader, err := NewScopeSpendAdmission(NewQuotaAuthority(NewInMemoryConsumptionLedger()), &failingTenantPolicies{err: boom})
	if err != nil {
		t.Fatalf("NewScopeSpendAdmission: %v", err)
	}
	if _, err := reader.ScopeSpend(context.Background(), project, admissionClock); !stderrors.Is(err, ErrAdmissionUndecidable) {
		t.Fatalf("unreadable tenant policy = %v, want undecidable", err)
	}

	reader, err = NewScopeSpendAdmission(NewQuotaAuthority(NewConsumptionLedger(&failingScanKV{err: boom})),
		NewInMemoryTenantSpendPolicyStore())
	if err != nil {
		t.Fatalf("NewScopeSpendAdmission: %v", err)
	}
	if _, err := reader.ScopeSpend(context.Background(), project, admissionClock); !stderrors.Is(err, ErrAdmissionUndecidable) {
		t.Fatalf("unreadable project window = %v, want undecidable", err)
	}
}

// signedSpend is a TenantSpendLookup answering one fixed result.
type signedSpend struct {
	limits *SpendLimits
	err    error
}

func (s signedSpend) LookupSpendLimits(_ context.Context, tenantID string) (*SpendLimits, error) {
	if tenantID != admissionTenant {
		return nil, stderrors.New("asked for tenant " + tenantID)
	}
	return s.limits, s.err
}

// TestScopeSpendSignedTenantPolicy asserts a tenant's signed spend policy
// bounds it on top of its own limits: either one spent defers, an absent one
// changes nothing, and one that cannot be read or verified is undecidable.
func TestScopeSpendSignedTenantPolicy(t *testing.T) {
	low, high := dailyTokens(5), dailyTokens(1000)
	for _, tc := range []struct {
		name     string
		own      SpendLimits
		signed   signedSpend
		deferred bool
		wantErr  bool
	}{
		{name: "signed limits spent", signed: signedSpend{limits: &low}, deferred: true},
		{name: "signed limits tighten the tenant's own", own: high, signed: signedSpend{limits: &low}, deferred: true},
		{name: "signed limits never loosen the tenant's own", own: low, signed: signedSpend{limits: &high}, deferred: true},
		{name: "within signed limits", signed: signedSpend{limits: &high}},
		{name: "no signed policy", own: high},
		{name: "unverifiable signed policy", signed: signedSpend{err: stderrors.New("bad signature")}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newSpendAxisRig(t)
			rig.charge(t, "p", "e1", 10)
			if err := rig.tenants.Put(context.Background(), &TenantSpendPolicy{TenantID: admissionTenant, Limits: tc.own}); err != nil {
				t.Fatalf("Put: %v", err)
			}
			reader, err := NewScopeSpendAdmission(NewQuotaAuthority(rig.ledger), rig.tenants, WithTenantSpendLookup(tc.signed))
			if err != nil {
				t.Fatalf("NewScopeSpendAdmission: %v", err)
			}
			verdict, err := reader.ScopeSpend(context.Background(), &Project{ID: "p", TenantID: admissionTenant}, admissionClock)
			if tc.wantErr {
				if !stderrors.Is(err, ErrAdmissionUndecidable) {
					t.Fatalf("error = %v, want undecidable", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ScopeSpend: %v", err)
			}
			if verdict.Deferred != tc.deferred {
				t.Fatalf("verdict = %+v, want deferred %v", verdict, tc.deferred)
			}
			if tc.deferred && verdict.Axis != AdmissionAxisTenantSpend {
				t.Fatalf("axis = %q, want the tenant's", verdict.Axis)
			}
		})
	}
}

// TestScopeSpendAdmitsWithinLimitsAndUnmetered asserts a project under its
// limits, and one with none, are admitted without a deferral.
func TestScopeSpendAdmitsWithinLimitsAndUnmetered(t *testing.T) {
	spendRig := newSpendAxisRig(t)
	spendRig.charge(t, "p", "e1", 10)
	for _, limits := range []SpendLimits{{}, dailyTokens(1000)} {
		verdict, err := spendRig.reader.ScopeSpend(context.Background(),
			&Project{ID: "p", TenantID: admissionTenant, Spend: limits}, admissionClock)
		if err != nil || verdict.Deferred {
			t.Fatalf("limits %+v: verdict=%+v err=%v, want an admission", limits, verdict, err)
		}
	}
}

// TestNewScopeSpendAdmissionRefusesMissingInputs asserts the constructor and
// the question refuse what they cannot use.
func TestNewScopeSpendAdmissionRefusesMissingInputs(t *testing.T) {
	var config *AdmissionConfigError
	if _, err := NewScopeSpendAdmission(nil, NewInMemoryTenantSpendPolicyStore()); !stderrors.As(err, &config) {
		t.Fatalf("no quota authority = %v, want a config error", err)
	}
	if _, err := NewScopeSpendAdmission(NewQuotaAuthority(NewInMemoryConsumptionLedger()), nil); !stderrors.As(err, &config) {
		t.Fatalf("no tenant policies = %v, want a config error", err)
	}
	spendRig := newSpendAxisRig(t)
	if _, err := spendRig.reader.ScopeSpend(context.Background(), nil, admissionClock); !stderrors.As(err, &config) {
		t.Fatalf("no project = %v, want a config error", err)
	}
}

// TestSpendDeferralReasonNamesDollars asserts a dollar window reads in dollars.
func TestSpendDeferralReasonNamesDollars(t *testing.T) {
	reason := spendDeferralReason("project p", &QuotaDecision{
		Window: "weekly", Axis: QuotaAxisEquivalentMicros, Used: 12_500_000, Limit: 10_000_000,
	})
	if !strings.Contains(reason, "$12.50 of $10.00 at list price") || strings.Contains(reason, "frees up") {
		t.Fatalf("reason = %q", reason)
	}
}

// spendDeferralCount reads the deferral counter for one project, axis and
// reason label.
func spendDeferralCount(projectID string, axis AdmissionAxis, reason string) float64 {
	return promtestutil.ToFloat64(metrics.GetMetrics().FactorySpendDeferrals.WithLabelValues(
		admissionTenant, projectID, string(axis), reason))
}

// TestSpendDeferralCountsItsQuotaReason asserts a token-limit and a
// cost-limit deferral each count under their own reason label.
func TestSpendDeferralCountsItsQuotaReason(t *testing.T) {
	rig := newSpendAxisRig(t)
	reporter, ok := rig.reader.(*scopeSpendAdmission)
	if !ok {
		t.Fatalf("reader is %T, want *scopeSpendAdmission", rig.reader)
	}
	for _, reason := range []QuotaReason{QuotaReasonTokenLimit, QuotaReasonCostLimit} {
		projectID := "reason-" + string(reason)
		before := spendDeferralCount(projectID, AdmissionAxisProjectSpend, string(reason))
		other := spendDeferralCount(projectID, AdmissionAxisProjectSpend, string(metrics.SpendDeferralReasonOther))

		reporter.report(context.Background(), &Project{ID: projectID, TenantID: admissionTenant}, ScopeSpendVerdict{
			Deferred: true, Axis: AdmissionAxisProjectSpend,
			Decision: &QuotaDecision{Window: "daily", Reason: reason},
		})

		if got := spendDeferralCount(projectID, AdmissionAxisProjectSpend, string(reason)) - before; got != 1 {
			t.Fatalf("%s deferral counted %v times under its reason, want once", reason, got)
		}
		if got := spendDeferralCount(projectID, AdmissionAxisProjectSpend, string(metrics.SpendDeferralReasonOther)); got != other {
			t.Fatalf("%s deferral counted under other", reason)
		}
	}
}

// TestSpendDeferralWithoutDecisionCountsOther asserts a deferral that
// carries no quota decision is counted as other and does not panic.
func TestSpendDeferralWithoutDecisionCountsOther(t *testing.T) {
	rig := newSpendAxisRig(t)
	reporter, ok := rig.reader.(*scopeSpendAdmission)
	if !ok {
		t.Fatalf("reader is %T, want *scopeSpendAdmission", rig.reader)
	}
	other := string(metrics.SpendDeferralReasonOther)
	before := spendDeferralCount("undecided", AdmissionAxisTenantSpend, other)

	reporter.report(context.Background(), &Project{ID: "undecided", TenantID: admissionTenant}, ScopeSpendVerdict{
		Deferred: true, Axis: AdmissionAxisTenantSpend, Reason: "spent",
	})

	if got := spendDeferralCount("undecided", AdmissionAxisTenantSpend, other) - before; got != 1 {
		t.Fatalf("a deferral without a decision counted %v times as other, want once", got)
	}
	if events := rig.auditor.all(); len(events) != 1 || events[0].Action != AuditActionSpendDeferred {
		t.Fatalf("audit = %+v, want one spend_deferred event", events)
	}
}

// TestEveryQuotaRefusalHasASpendDeferralLabel parses account_quota.go and
// fails when a refusing QuotaReason is added without its own value in the
// metrics package's closed reason set, so the label would silently read
// other.
func TestEveryQuotaRefusalHasASpendDeferralLabel(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "account_quota.go", nil, 0)
	if err != nil {
		t.Fatalf("parse account_quota.go: %v", err)
	}
	var refusals []QuotaReason
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || value.Type == nil || len(value.Values) != 1 {
				continue
			}
			if ident, ok := value.Type.(*ast.Ident); !ok || ident.Name != "QuotaReason" {
				continue
			}
			lit, ok := value.Values[0].(*ast.BasicLit)
			if !ok {
				t.Fatalf("QuotaReason %s is not a string literal", value.Names[0].Name)
			}
			reason := QuotaReason(strings.Trim(lit.Value, `"`))
			if reason != QuotaReasonWithinLimits {
				refusals = append(refusals, reason)
			}
		}
	}
	if len(refusals) == 0 {
		t.Fatal("found no refusing QuotaReason constants in account_quota.go")
	}
	for _, reason := range refusals {
		if got := metrics.SpendDeferralReasonLabel(string(reason)); string(got) != string(reason) {
			t.Errorf("QuotaReason %q labels as %q: add it to metrics.SpendDeferralReason", reason, got)
		}
	}
	if got := metrics.SpendDeferralReasonLabel(string(QuotaReasonWithinLimits)); got != metrics.SpendDeferralReasonOther {
		t.Errorf("within_limits labels as %q, want other", got)
	}
}
