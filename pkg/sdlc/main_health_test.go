// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"testing"
	"time"
)

// TestSF_LN_03_MainHealthRecord: main's CI result is recorded per project in
// the store, re-recorded under the version guard, and read by nobody else.
func TestSF_LN_03_MainHealthRecord(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC)
	store := newTestStore(t)
	binding := testBinding()

	if _, err := store.GetMainHealth(ctx, testTenant, testProject); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMainHealth with no record: err = %v, want ErrNotFound", err)
	}

	forge := newFakeForge()
	forge.checks[fakeForgeHeadSHA] = []ForgeCheckRun{
		baseCheck("lint", "completed", "success", now),
		baseCheck("test", "completed", "failure", now),
	}
	health, err := RecordMainHealth(ctx, testTenant, forge, store, binding, "main", now)
	if err != nil {
		t.Fatalf("RecordMainHealth (red): %v", err)
	}
	if health.CI != CIFailure || !health.Base().Red() || health.HeadSHA != fakeForgeHeadSHA ||
		health.Branch != "main" || health.ProjectID != testProject || health.Version != 1 || !health.CheckedAt.Equal(now) {
		t.Fatalf("red record = %+v, want CI failure on main at %s, version 1, checked %s", health, fakeForgeHeadSHA, now)
	}
	held, err := store.GetMainHealth(ctx, testTenant, testProject)
	if err != nil {
		t.Fatalf("GetMainHealth: %v", err)
	}
	if held.CI != CIFailure || held.Version != 1 || held.HeadSHA != fakeForgeHeadSHA {
		t.Fatalf("held = %+v, want the red record at version 1", held)
	}

	later := now.Add(10 * time.Minute)
	forge.checks[fakeForgeHeadSHA] = []ForgeCheckRun{
		baseCheck("lint", "completed", "success", later),
		baseCheck("test", "completed", "success", later),
	}
	health, err = RecordMainHealth(ctx, testTenant, forge, store, binding, "main", later)
	if err != nil {
		t.Fatalf("RecordMainHealth (green): %v", err)
	}
	if health.Version != 2 || health.Base().Red() || health.CI != CISuccess || !health.CheckedAt.Equal(later) {
		t.Fatalf("green record = %+v, want CI success at version 2", health)
	}

	stale := *held
	if err := store.SaveMainHealth(ctx, testTenant, &stale); err == nil {
		t.Fatal("a save at a stale version succeeded")
	} else {
		var conflict *VersionConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("stale save: err = %v, want *VersionConflictError", err)
		}
	}

	if err := store.SaveMainHealth(ctx, testTenant, &MainHealth{Branch: "main"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("save without a project: err = %v, want ErrInvalidInput", err)
	}
	if err := store.SaveMainHealth(ctx, testTenant, &MainHealth{ProjectID: testProject}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("save without a branch: err = %v, want ErrInvalidInput", err)
	}
	if _, err := RecordMainHealth(ctx, testTenant, forge, store, nil, "main", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nil binding: err = %v, want ErrInvalidInput", err)
	}
	noProject := testBinding()
	noProject.ProjectID = ""
	if _, err := RecordMainHealth(ctx, testTenant, forge, store, noProject, "main", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("binding without a project: err = %v, want ErrInvalidInput", err)
	}

	if _, err := store.GetMainHealth(ctx, "tenant-b", testProject); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another tenant read main health: err = %v, want ErrNotFound", err)
	}
}

// racingBranchForge saves a newer main-health record while the forge is
// being read, as a second, faster poll would.
type racingBranchForge struct {
	*fakeForge
	during func()
}

func (f *racingBranchForge) GetBranch(ctx context.Context, repo RepoRef, name string) (*ForgeBranch, error) {
	if f.during != nil {
		during := f.during
		f.during = nil
		during()
	}
	return f.fakeForge.GetBranch(ctx, repo, name)
}

// TestSF_LN_03_MainHealthSlowPollLoses: a poll whose forge read overlaps a
// newer poll's save loses the guarded write, and an observation older than
// the stored one is refused, so an older green never overwrites a newer red.
func TestSF_LN_03_MainHealthSlowPollLoses(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC)
	store := newTestStore(t)
	binding := testBinding()

	green := newFakeForge()
	green.checks[fakeForgeHeadSHA] = []ForgeCheckRun{baseCheck("test", "completed", "success", now)}
	red := newFakeForge()
	red.checks[fakeForgeHeadSHA] = []ForgeCheckRun{baseCheck("test", "completed", "failure", now)}

	newer := now.Add(time.Minute)
	slow := &racingBranchForge{fakeForge: green, during: func() {
		if _, err := RecordMainHealth(ctx, testTenant, red, store, binding, "main", newer); err != nil {
			t.Errorf("newer poll: %v", err)
		}
	}}
	if _, err := RecordMainHealth(ctx, testTenant, slow, store, binding, "main", now); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("slow poll: err = %v, want ErrVersionConflict", err)
	}
	held, err := store.GetMainHealth(ctx, testTenant, testProject)
	if err != nil {
		t.Fatalf("GetMainHealth: %v", err)
	}
	if held.CI != CIFailure || !held.CheckedAt.Equal(newer) {
		t.Fatalf("held = %+v, want the newer red record", held)
	}

	if _, err := RecordMainHealth(ctx, testTenant, green, store, binding, "main", now); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("older observation: err = %v, want ErrVersionConflict", err)
	}
	if held, err = store.GetMainHealth(ctx, testTenant, testProject); err != nil || held.CI != CIFailure {
		t.Fatalf("after an older observation: held = %+v, err = %v, want the red record", held, err)
	}
}

// TestSF_LN_03_MainHealthForgeFailure: a forge read that fails is returned
// and nothing is recorded.
func TestSF_LN_03_MainHealthForgeFailure(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC)
	boom := errors.New("forge unavailable")

	for _, tc := range []struct {
		name string
		set  func(*fakeForge)
	}{
		{"GetBranch", func(f *fakeForge) { f.getBranchErr = boom }},
		{"ListCheckRuns", func(f *fakeForge) { f.listChecksErr = boom }},
	} {
		store := newTestStore(t)
		forge := newFakeForge()
		tc.set(forge)
		if _, err := RecordMainHealth(ctx, testTenant, forge, store, testBinding(), "main", now); !errors.Is(err, boom) {
			t.Fatalf("%s failure: err = %v, want %v", tc.name, err, boom)
		}
		if _, err := store.GetMainHealth(ctx, testTenant, testProject); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s failure saved a record: err = %v, want ErrNotFound", tc.name, err)
		}
	}
}

// TestSF_LN_03_LaunchGateReadsMainHealth: the launch gate reads the recorded
// main health: red admits only main-fix work, green admits.
func TestSF_LN_03_LaunchGateReadsMainHealth(t *testing.T) {
	policy, err := LaneLaunchPolicyFor(testBinding())
	if err != nil {
		t.Fatalf("LaneLaunchPolicyFor: %v", err)
	}
	red := &MainHealth{ProjectID: testProject, Branch: "main", HeadSHA: fakeForgeHeadSHA, CI: CIFailure}
	green := &MainHealth{ProjectID: testProject, Branch: "main", HeadSHA: fakeForgeHeadSHA, CI: CISuccess}

	checkLaneLaunch(t, "red refuses a plain lane", policy, red.Base(), nil,
		LaneLaunchCandidate{Issue: 7}, LaneLaunchDecision{Reason: LaneLaunchRedBase})
	checkLaneLaunch(t, "red admits main-fix", policy, red.Base(), nil,
		LaneLaunchCandidate{Issue: 7, Labels: []string{DefaultMainFixLabel}}, LaneLaunchDecision{Admit: true})
	checkLaneLaunch(t, "green admits", policy, green.Base(), nil,
		LaneLaunchCandidate{Issue: 7}, LaneLaunchDecision{Admit: true})

	base := red.Base()
	if base.Branch != "main" || base.HeadSHA != fakeForgeHeadSHA || base.CI != CIFailure {
		t.Fatalf("Base() = %+v, want the record's branch, head and CI", base)
	}
}
