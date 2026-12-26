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
	"slices"
	"strings"
	"testing"
	"time"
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

// scanRig is a sweeper over one bound project on a fake forge.
type scanRig struct {
	store   *Store
	forge   *fakeForge
	now     time.Time
	sweeper *SecurityScanSweeper
	tenants *fakeTenants
}

func newScanRig(t *testing.T, policy SecurityScanPolicy) *scanRig {
	t.Helper()
	rig := &scanRig{
		store: newTestStore(t), forge: newFakeForge(),
		now:     time.Date(2026, 12, 9, 6, 0, 0, 0, time.UTC),
		tenants: &fakeTenants{ids: []string{testTenant}},
	}
	b := testBinding()
	b.SecurityScan = policy
	if _, err := rig.store.PutBinding(context.Background(), testTenant, b); err != nil {
		t.Fatal(err)
	}
	sweeper, err := NewSecurityScanSweeper(SecurityScanSweeperConfig{
		Bindings: rig.store, Forges: &fakeForges{forge: rig.forge}, Now: func() time.Time { return rig.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	rig.sweeper = sweeper
	return rig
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

// TestSecurityScanSweeper_TheForgeDecidesAfterARestart: a fresh sweeper (a
// restarted daemon, a second node) finds the week's issue on the forge, even
// closed, and files nothing.
func TestSecurityScanSweeper_TheForgeDecidesAfterARestart(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.forge.putIssue(12, "Weekly security scan, 2026-W50")
	rig.forge.issues[12].State = "closed"
	if n := rig.sweep(t); n != 0 || len(rig.filed()) != 0 {
		t.Fatalf("filed %d over the week's existing issue", n)
	}
}

// TestSecurityScanSweeper_FilesNothingBlind: a listing that fails files
// nothing and is reported; the next pass files once the forge answers.
func TestSecurityScanSweeper_FilesNothingBlind(t *testing.T) {
	rig := newScanRig(t, SecurityScanPolicy{Weekly: true})
	rig.forge.listIssuesErr = errors.New("forge down")
	n, err := rig.sweeper.Sweep(context.Background(), rig.tenants)
	if err != nil || n != 0 {
		t.Fatalf("Sweep = %d, %v", n, err)
	}
	if failures := rig.sweeper.SweepFailures(); len(failures) != 1 {
		t.Fatalf("failures = %v, want the listing's", failures)
	}
	if len(rig.filed()) != 0 {
		t.Fatal("a scan was filed without knowing whether the week had one")
	}
	rig.forge.listIssuesErr = nil
	if n := rig.sweep(t); n != 1 {
		t.Fatalf("the recovered pass filed %d, want 1", n)
	}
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
	if _, err := NewSecurityScanSweeper(SecurityScanSweeperConfig{Forges: &fakeForges{}}); err == nil {
		t.Fatal("no bindings accepted")
	}
	if _, err := NewSecurityScanSweeper(SecurityScanSweeperConfig{Bindings: newTestStore(t)}); err == nil {
		t.Fatal("no forges accepted")
	}
	s, err := NewSecurityScanSweeper(SecurityScanSweeperConfig{Bindings: newTestStore(t), Forges: &fakeForges{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sweep(context.Background(), nil); err == nil {
		t.Fatal("a sweep with no tenants claimed a clean pass")
	}
}
