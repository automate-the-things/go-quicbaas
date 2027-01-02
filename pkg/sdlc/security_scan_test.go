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

package sdlc

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestSecurityScanPolicy_Validate: off needs nothing; labels belong to a scan
// that runs, each named once.
func TestSecurityScanPolicy_Validate(t *testing.T) {
	cases := map[string]struct {
		policy SecurityScanPolicy
		field  string
	}{
		"off":                {SecurityScanPolicy{}, ""},
		"weekly":             {SecurityScanPolicy{Weekly: true}, ""},
		"weekly, labelled":   {SecurityScanPolicy{Weekly: true, Labels: []string{"task:ready", "area:security"}}, ""},
		"labels, no scan":    {SecurityScanPolicy{Labels: []string{"area:security"}}, "security_scan.labels"},
		"empty label":        {SecurityScanPolicy{Weekly: true, Labels: []string{"a", " "}}, "security_scan.labels[1]"},
		"label listed twice": {SecurityScanPolicy{Weekly: true, Labels: []string{"Sec", " sec"}}, "security_scan.labels[1]"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := tc.policy.Validate()
			if tc.field == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			var invalid *InvalidInputError
			if !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Fatalf("Validate = %v, want a refusal of %s", err, tc.field)
			}
		})
	}
	b := testBinding()
	b.SecurityScan = SecurityScanPolicy{Labels: []string{"x"}}
	var invalid *InvalidInputError
	if err := b.Validate(); !errors.As(err, &invalid) || invalid.Field != "security_scan.labels" {
		t.Fatalf("binding Validate = %v, want a refusal of security_scan.labels", err)
	}
}

// TestSecurityScanWeek: the ISO week in UTC and its Monday midnight, across a
// year boundary and from a zone ahead of UTC.
func TestSecurityScanWeek(t *testing.T) {
	cases := []struct {
		at    time.Time
		name  string
		start time.Time
	}{
		{time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC), "2026-W50", time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)},
		{time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC), "2026-W51", time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)},
		{time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), "2026-W53", time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)},
		{time.Date(2026, 12, 14, 8, 0, 0, 0, time.FixedZone("ahead", 10*3600)), "2026-W50", time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		name, start := SecurityScanWeek(tc.at)
		if name != tc.name || !start.Equal(tc.start) {
			t.Errorf("SecurityScanWeek(%s) = %s %s, want %s %s", tc.at, name, start, tc.name, tc.start)
		}
	}
}

// scanForge is the fake forge with the two faults a filing must survive: a
// create whose answer is lost although the issue exists, and a reader that
// counts how often the week's issue is asked for.
type scanForge struct {
	*fakeForge
	loseAnswer atomic.Bool
	reads      atomic.Int32
	since      atomic.Pointer[time.Time]
	deadline   atomic.Pointer[time.Time]

	// beforeCreate, when set, runs before each create reaches the forge.
	beforeCreate func()
}

func (f *scanForge) CreateIssue(ctx context.Context, repo RepoRef, spec IssueSpec) (*ForgeIssue, error) {
	if at, ok := ctx.Deadline(); ok {
		f.deadline.Store(&at)
	}
	if f.beforeCreate != nil {
		f.beforeCreate()
	}
	issue, err := f.fakeForge.CreateIssue(ctx, repo, spec)
	if err == nil && f.loseAnswer.Load() {
		return nil, errors.New("connection reset before the answer")
	}
	return issue, err
}

func (f *scanForge) GetIssue(ctx context.Context, repo RepoRef, number int) (*ForgeIssue, error) {
	f.reads.Add(1)
	return f.fakeForge.GetIssue(ctx, repo, number)
}

func (f *scanForge) ListIssues(ctx context.Context, repo RepoRef, filter IssueFilter) ([]ForgeIssue, error) {
	f.since.Store(&filter.Since)
	return f.fakeForge.ListIssues(ctx, repo, filter)
}

// ForgeFor implements ForgeResolver.
func (f *scanForge) ForgeFor(context.Context, string, ForgeConfig) (ForgeBackend, error) {
	return f, nil
}

// scanRig is a sweeper over one bound project on a fake forge.
type scanRig struct {
	store   *Store
	forge   *scanForge
	now     time.Time
	sweeper *SecurityScanSweeper
	tenants *fakeTenants
}

func newScanRig(t *testing.T, policy SecurityScanPolicy) *scanRig {
	t.Helper()
	return newScanRigIn(t, testTenant, policy)
}

// newScanRigIn binds the project in tenantID.
func newScanRigIn(t *testing.T, tenantID string, policy SecurityScanPolicy) *scanRig {
	t.Helper()
	rig := &scanRig{
		store: newTestStore(t), forge: &scanForge{fakeForge: newFakeForge()},
		now:     time.Date(2026, 12, 9, 6, 0, 0, 0, time.UTC),
		tenants: &fakeTenants{ids: []string{testTenant}},
	}
	b := testBinding()
	b.SecurityScan = policy
	if _, err := rig.store.PutBinding(context.Background(), tenantID, b); err != nil {
		t.Fatal(err)
	}
	rig.sweeper = rig.newSweeper(t)
	return rig
}

// newSweeper is another node's sweeper, or this node's after a restart: the
// store and the forge are shared, the memory is not.
func (r *scanRig) newSweeper(t *testing.T) *SecurityScanSweeper {
	t.Helper()
	sweeper, err := NewSecurityScanSweeper(SecurityScanSweeperConfig{
		Bindings: r.store, Forges: r.forge, Filings: r.store, Now: func() time.Time { return r.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return sweeper
}

// record is the project's filing record, which must exist.
func (r *scanRig) record(t *testing.T) *SecurityScanFiling {
	t.Helper()
	filing := getFiling(t, r.store)
	if filing == nil {
		t.Fatal("the project has no filing record")
	}
	return filing
}

// sweepFails runs one pass that must file nothing and report one failure.
func (r *scanRig) sweepFails(t *testing.T) error {
	t.Helper()
	before := len(r.filed())
	n, err := r.sweeper.Sweep(context.Background(), r.tenants)
	if err != nil || n != 0 {
		t.Fatalf("Sweep = %d, %v, want nothing filed", n, err)
	}
	if got := len(r.filed()); got != before {
		t.Fatalf("the failing pass left %d issues, want %d", got, before)
	}
	failures := r.sweeper.SweepFailures()
	if len(failures) != 1 {
		t.Fatalf("failures = %v, want one", failures)
	}
	return failures[0]
}

func (r *scanRig) sweep(t *testing.T) int {
	t.Helper()
	n, err := r.sweeper.Sweep(context.Background(), r.tenants)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if failures := r.sweeper.SweepFailures(); len(failures) > 0 {
		t.Fatalf("Sweep deferred failures: %v", failures)
	}
	return n
}

func (r *scanRig) filed() []IssueSpec {
	r.forge.mu.Lock()
	defer r.forge.mu.Unlock()
	return append([]IssueSpec(nil), r.forge.filed...)
}

// TestSecurityScanSweeper_FilesOnePerWeek: an opted-in project gets the
// week's scan issue, labelled and stating its acceptance; later passes that
// week file nothing, the next week files again.
func TestSecurityScanSweeper_FilesOnePerWeek(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true, Labels: []string{" task:ready "}})
	if n := rig.sweep(t); n != 1 {
		t.Fatalf("first pass filed %d, want 1", n)
	}
	filed := rig.filed()
	if len(filed) != 1 {
		t.Fatalf("filed %d issues, want 1", len(filed))
	}
	spec := filed[0]
	if spec.Title != "Weekly security scan, 2026-W50" {
		t.Errorf("title = %q", spec.Title)
	}
	if !slices.Equal(spec.Labels, []string{"task:ready"}) {
		t.Errorf("labels = %v", spec.Labels)
	}
	for _, want := range []string{"govulncheck", "gosec", "gitleaks", "## Acceptance", testBinding().Repo().String()} {
		if !strings.Contains(spec.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, spec.Body)
		}
	}
	rig.now = rig.now.Add(36 * time.Hour)
	if n := rig.sweep(t); n != 0 || len(rig.filed()) != 1 {
		t.Fatalf("a second pass in the week filed %d (total %d)", n, len(rig.filed()))
	}
	rig.now = time.Date(2026, 12, 14, 0, 30, 0, 0, time.UTC)
	if n := rig.sweep(t); n != 1 {
		t.Fatalf("the next week's pass filed %d, want 1", n)
	}
	if got := rig.filed()[1].Title; got != "Weekly security scan, 2026-W51" {
		t.Fatalf("next week's title = %q", got)
	}
}

// TestSecurityScanSweeper_TheRecordDecidesAfterARestart: a fresh sweeper over
// the same store files nothing while the recorded issue exists, even closed,
// and asks the forge for it once in the week.
func TestSecurityScanSweeper_TheRecordDecidesAfterARestart(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	if n := rig.sweep(t); n != 1 {
		t.Fatalf("first pass filed %d, want 1", n)
	}
	rig.forge.issues[rig.record(t).Issue].State = "closed"
	// The record decides, not the title: a renamed issue is still the week's.
	rig.forge.issues[rig.record(t).Issue].Title = "renamed"
	rig.sweeper = rig.newSweeper(t)
	for range 3 {
		if n := rig.sweep(t); n != 0 || len(rig.filed()) != 1 {
			t.Fatalf("filed %d over the recorded issue (total %d)", n, len(rig.filed()))
		}
	}
	if got := rig.forge.reads.Load(); got != 1 {
		t.Fatalf("the recorded issue was read %d times, want once", got)
	}
}

// TestSecurityScanSweeper_AForeignIssueWithTheTitleDoesNotCount: anybody may
// open an issue with the week's title, so it does not stop the scan.
func TestSecurityScanSweeper_AForeignIssueWithTheTitleDoesNotCount(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.forge.putIssue(12, "Weekly security scan, 2026-W50")
	if n := rig.sweep(t); n != 1 || len(rig.filed()) != 1 {
		t.Fatalf("filed %d, want the scan beside the foreign issue", n)
	}
}

// TestSecurityScanSweeper_ManyNodesFileOneIssue: sweepers that share only the
// store and the forge file one issue between them. A create waits until every
// other sweeper has reached its own create or ended its pass, so sweepers that
// decide by what the forge holds all decide to file.
func TestSecurityScanSweeper_ManyNodesFileOneIssue(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	var filed atomic.Int32
	const nodes = 12
	var wg, decided sync.WaitGroup
	decided.Add(nodes)
	rig.forge.beforeCreate = func() {
		decided.Done()
		decided.Wait()
	}
	start := make(chan struct{})
	for range nodes {
		sweeper := rig.newSweeper(t)
		wg.Go(func() {
			<-start
			n, err := sweeper.Sweep(context.Background(), rig.tenants)
			if n == 0 {
				decided.Done()
			}
			if err != nil {
				t.Errorf("Sweep: %v", err)
			}
			if failures := sweeper.SweepFailures(); len(failures) > 0 {
				t.Errorf("a sweeper that lost the claim reported %v", failures)
			}
			filed.Add(int32(n))
		})
	}
	close(start)
	wg.Wait()
	if got := len(rig.filed()); got != 1 || filed.Load() != 1 {
		t.Fatalf("%d issues filed, %d reported, want 1 and 1", got, filed.Load())
	}
}

// TestSecurityScanSweeper_AdoptsTheIssueOfAStoppedHolder: the create landed
// and its holder never recorded it. The claim is respected while it is live;
// then the next sweeper finds the issue by the claim's token, records it and
// files nothing.
func TestSecurityScanSweeper_AdoptsTheIssueOfAStoppedHolder(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.forge.loseAnswer.Store(true)
	if n, err := rig.sweeper.Sweep(context.Background(), rig.tenants); err != nil || n != 0 {
		t.Fatalf("Sweep = %d, %v", n, err)
	}
	if failures := rig.sweeper.SweepFailures(); len(failures) != 1 {
		t.Fatalf("failures = %v, want the create's", failures)
	}
	rig.forge.loseAnswer.Store(false)
	claim := rig.record(t)
	if claim.Issue != 0 {
		t.Fatalf("record = %+v, want the claim left in place", claim)
	}
	// A copy of the body, as anybody may post once the issue is public, has a
	// higher number and does not displace the original.
	original := fakeFirstFiledIssue
	rig.forge.putIssue(original+1, "copy").Body = rig.forge.issues[original].Body

	rig.sweeper = rig.newSweeper(t)
	rig.now = rig.now.Add(SecurityScanClaimTTL - time.Second)
	if n := rig.sweep(t); n != 0 || rig.forge.issueListings != 0 {
		t.Fatalf("a live claim was not respected: filed %d, listed %d times", n, rig.forge.issueListings)
	}
	rig.now = rig.now.Add(time.Second)
	if n := rig.sweep(t); n != 0 || len(rig.filed()) != 1 {
		t.Fatalf("the takeover filed %d (total %d), want the issue adopted", n, len(rig.filed()))
	}
	if got := rig.record(t); got.Issue != original {
		t.Fatalf("recorded issue %d, want %d", got.Issue, original)
	}
	if since := rig.forge.since.Load(); since == nil || !since.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("listed since %v, want the week's Monday", since)
	}
}

// TestSecurityScanSweeper_FilesForAHolderThatNeverCreated: a stale claim with
// no issue is taken over with a new token, and the scan is filed.
func TestSecurityScanSweeper_FilesForAHolderThatNeverCreated(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.forge.createIssueErr = errors.New("forge down")
	_ = rig.sweepFails(t)
	stale := rig.record(t)
	rig.forge.createIssueErr = nil
	rig.sweeper = rig.newSweeper(t)
	rig.now = rig.now.Add(SecurityScanClaimTTL)
	if n := rig.sweep(t); n != 1 || len(rig.filed()) != 1 {
		t.Fatalf("the takeover filed %d, want 1", n)
	}
	got := rig.record(t)
	if got.Token == stale.Token || got.Issue != fakeFirstFiledIssue {
		t.Fatalf("record = %+v, want a new token and the issue", got)
	}
	body := rig.filed()[0].Body
	if !strings.HasSuffix(strings.TrimSpace(body), "-->") || !strings.Contains(body, got.Token) {
		t.Fatalf("the body does not end with the claim's comment:\n%s", body)
	}
}

// TestSecurityScanSweeper_TheCreateIsBounded: the create must end well inside
// the life of the claim it is made under.
func TestSecurityScanSweeper_TheCreateIsBounded(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.sweep(t)
	at := rig.forge.deadline.Load()
	if at == nil || time.Until(*at) > 2*time.Minute {
		t.Fatalf("create deadline = %v, want one within 2 minutes", at)
	}
}

// TestSecurityScanSweeper_FilesNothingBlind: a takeover whose listing fails,
// and a recorded issue that cannot be read, file nothing and are reported; the
// next pass settles each once the forge answers.
func TestSecurityScanSweeper_FilesNothingBlind(t *testing.T) {
	down := errors.New("forge down")
	t.Run("the takeover's listing", func(t *testing.T) {
		rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
		rig.forge.createIssueErr = down
		_ = rig.sweepFails(t)
		rig.forge.createIssueErr, rig.forge.listIssuesErr = nil, down
		rig.now = rig.now.Add(SecurityScanClaimTTL)
		if err := rig.sweepFails(t); !errors.Is(err, down) {
			t.Fatalf("failure = %v, want the listing's", err)
		}
		rig.forge.listIssuesErr = nil
		if n := rig.sweep(t); n != 1 {
			t.Fatalf("the recovered pass filed %d, want 1", n)
		}
	})
	t.Run("the recorded issue", func(t *testing.T) {
		rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
		rig.sweep(t)
		rig.sweeper = rig.newSweeper(t)
		rig.forge.getIssueErr = down
		if err := rig.sweepFails(t); !errors.Is(err, down) {
			t.Fatalf("failure = %v, want the read's", err)
		}
		rig.forge.getIssueErr = nil
		if n := rig.sweep(t); n != 0 || len(rig.filed()) != 1 {
			t.Fatalf("the recovered pass filed %d, want 0", n)
		}
	})
}

// TestSecurityScanSweeper_ADeletedIssueIsFiledAgain: a recorded issue the
// forge no longer has does not count as filed.
func TestSecurityScanSweeper_ADeletedIssueIsFiledAgain(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.sweep(t)
	delete(rig.forge.issues, rig.record(t).Issue)
	rig.sweeper = rig.newSweeper(t)
	if n := rig.sweep(t); n != 1 || len(rig.filed()) != 2 {
		t.Fatalf("filed %d (total %d), want the scan filed again", n, len(rig.filed()))
	}
}

// githubIssueError is what the GitHub adapter's GetIssue answers when GitHub
// refuses the read with status.
func githubIssueError(t *testing.T, number, status int) error {
	t.Helper()
	backend, stub := newGitHubStub(t)
	stub.json("GET /repos/acme/widgets/issues/"+strconv.Itoa(number), status, map[string]string{"message": "refused"})
	_, err := backend.GetIssue(context.Background(), githubRepo, number)
	var refused *ForgeAPIError
	if !errors.As(err, &refused) || refused.Status != status {
		t.Fatalf("GetIssue = %v, want a *ForgeAPIError with status %d", err, status)
	}
	return err
}

// TestSecurityScanSweeper_AnIssueTheForgeSaysIsGoneIsFiledAgain: GitHub answers
// 410 Gone, not 404, for a deleted issue; the scan is filed again, once.
func TestSecurityScanSweeper_AnIssueTheForgeSaysIsGoneIsFiledAgain(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.sweep(t)
	deleted := rig.record(t).Issue
	rig.forge.getIssueErr = githubIssueError(t, deleted, http.StatusGone)
	rig.sweeper = rig.newSweeper(t)
	if n := rig.sweep(t); n != 1 || len(rig.filed()) != 2 {
		t.Fatalf("filed %d (total %d), want the scan filed again", n, len(rig.filed()))
	}
	if issue := rig.record(t).Issue; issue == 0 || issue == deleted {
		t.Fatalf("the record holds issue %d, want the new one", issue)
	}
	rig.forge.getIssueErr = nil
	rig.sweeper = rig.newSweeper(t)
	if n := rig.sweep(t); n != 0 || len(rig.filed()) != 2 {
		t.Fatalf("filed %d (total %d) on the next pass, want nothing more", n, len(rig.filed()))
	}
}

// TestSecurityScanSweeper_AnotherForgeErrorFilesNothing: a forge that fails to
// answer for the recorded issue has not said it is deleted.
func TestSecurityScanSweeper_AnotherForgeErrorFilesNothing(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.sweep(t)
	recorded := rig.record(t).Issue
	refusal := githubIssueError(t, recorded, http.StatusInternalServerError)
	rig.forge.getIssueErr = refusal
	rig.sweeper = rig.newSweeper(t)
	if err := rig.sweepFails(t); !errors.Is(err, refusal) {
		t.Fatalf("the pass reports %v, want the forge's error", err)
	}
	if issue := rig.record(t).Issue; issue != recorded {
		t.Fatalf("the record holds issue %d, want %d kept", issue, recorded)
	}
}

// TestSecurityScanSweeper_AnotherRepositoryIsScannedToo: the record is of one
// repository, so a project bound to another gets that one's scan.
func TestSecurityScanSweeper_AnotherRepositoryIsScannedToo(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.sweep(t)
	b, err := rig.store.GetBinding(context.Background(), testTenant, testProject)
	if err != nil {
		t.Fatal(err)
	}
	b.Forge.Repo = "other"
	if _, err := rig.store.PutBinding(context.Background(), testTenant, b); err != nil {
		t.Fatal(err)
	}
	if n := rig.sweep(t); n != 1 || len(rig.filed()) != 2 {
		t.Fatalf("filed %d for the new repository, want 1", n)
	}
}

// TestSecurityScanSweeper_ANodeBehindTheWeekFilesNothing: a node whose clock
// is still in last week does not replace this week's record.
func TestSecurityScanSweeper_ANodeBehindTheWeekFilesNothing(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.sweep(t)
	rig.now = time.Date(2026, 12, 6, 23, 59, 0, 0, time.UTC)
	rig.sweeper = rig.newSweeper(t)
	if n := rig.sweep(t); n != 0 || len(rig.filed()) != 1 {
		t.Fatalf("filed %d for the week that ended", n)
	}
}

// TestSecurityScanSweeper_VisitsTheSystemTenantOnce: a project bound in the
// system tenant is scanned whether or not the tenant listing names that
// tenant, and no tenant is visited twice in a pass.
func TestSecurityScanSweeper_VisitsTheSystemTenantOnce(t *testing.T) {
	system := orchestration.SystemTenantID
	for name, listed := range map[string][]string{
		"not listed":   {testTenant},
		"listed":       {testTenant, system},
		"listed twice": {system, testTenant, system, testTenant},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newScanRigIn(t, system, SecurityScanPolicy{Weekly: true})
			bindings := &visitedBindings{BindingReader: rig.store}
			rig.sweeper.bindings = bindings
			rig.tenants.ids = listed
			if n := rig.sweep(t); n != 1 || len(rig.filed()) != 1 {
				t.Errorf("filed %d for the system tenant's project (total %d), want 1", n, len(rig.filed()))
			}
			if want := []string{system, testTenant}; !slices.Equal(bindings.visited, want) {
				t.Errorf("visited tenants %q, want %q", bindings.visited, want)
			}
		})
	}
}

// visitedBindings notes each tenant whose bindings are listed.
type visitedBindings struct {
	BindingReader
	visited []string
}

func (b *visitedBindings) ListBindings(ctx context.Context, tenantID string) ([]*ProjectBinding, error) {
	b.visited = append(b.visited, tenantID)
	return b.BindingReader.ListBindings(ctx, tenantID)
}

// TestSecurityScanSweeper_AProjectThatDidNotOptInIsLeftAlone: no policy, no
// issue and no forge call.
func TestSecurityScanSweeper_AProjectThatDidNotOptInIsLeftAlone(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{})
	if n := rig.sweep(t); n != 0 || len(rig.filed()) != 0 {
		t.Fatalf("filed %d for a project with no scan", n)
	}
	if rig.forge.issueListings != 0 {
		t.Fatalf("listed issues %d times for a project with no scan", rig.forge.issueListings)
	}
}

// TestNewSecurityScanSweeper_RequiresItsCollaborators.
func TestNewSecurityScanSweeper_RequiresItsCollaborators(t *testing.T) {
	if _, err := NewSecurityScanSweeper(SecurityScanSweeperConfig{Forges: &fakeForges{}, Filings: newTestStore(t)}); err == nil {
		t.Fatal("no bindings accepted")
	}
	if _, err := NewSecurityScanSweeper(SecurityScanSweeperConfig{Bindings: newTestStore(t), Filings: newTestStore(t)}); err == nil {
		t.Fatal("no forges accepted")
	}
	if _, err := NewSecurityScanSweeper(SecurityScanSweeperConfig{Bindings: newTestStore(t), Forges: &fakeForges{}}); err == nil {
		t.Fatal("no filings accepted")
	}
	s, err := NewSecurityScanSweeper(SecurityScanSweeperConfig{Bindings: newTestStore(t), Forges: &fakeForges{}, Filings: newTestStore(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sweep(context.Background(), nil); err == nil {
		t.Fatal("a sweep with no tenants claimed a clean pass")
	}
}
