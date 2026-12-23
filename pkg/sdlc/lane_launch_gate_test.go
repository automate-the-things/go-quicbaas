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
	"errors"
	"reflect"
	"testing"
)

func launchPulls(drafts ...bool) []LaneLaunchPull {
	pulls := make([]LaneLaunchPull, 0, len(drafts))
	for i, draft := range drafts {
		pulls = append(pulls, LaneLaunchPull{Number: 100 + i, HeadRef: "row/other", Draft: draft, Issues: []int{900 + i}, Continuable: true})
	}
	return pulls
}

func copyLaunchPulls(pulls []LaneLaunchPull) []LaneLaunchPull {
	if pulls == nil {
		return nil
	}
	out := make([]LaneLaunchPull, len(pulls))
	for i, pull := range pulls {
		out[i] = pull
		if pull.Issues != nil {
			out[i].Issues = append([]int{}, pull.Issues...)
		}
	}
	return out
}

func checkLaneLaunch(t *testing.T, name string, policy LaneLaunchPolicy, base BaseState, pulls []LaneLaunchPull, c LaneLaunchCandidate, want LaneLaunchDecision) {
	t.Helper()
	pullsBefore := copyLaunchPulls(pulls)
	var labelsBefore []string
	if c.Labels != nil {
		labelsBefore = append([]string{}, c.Labels...)
	}
	got, err := GateLaneLaunch(policy, base, pulls, c)
	if err != nil {
		t.Fatalf("%s: unexpected error %v", name, err)
	}
	if !reflect.DeepEqual(pulls, pullsBefore) || !reflect.DeepEqual(c.Labels, labelsBefore) {
		t.Fatalf("%s: the gate modified its inputs", name)
	}
	if got.Admit != want.Admit || got.Branch != want.Branch || got.PullRequest != want.PullRequest || got.Reason != want.Reason {
		t.Fatalf("%s: decision = %+v, want %+v", name, got, want)
	}
	if got.Admit {
		if got.Reason != "" {
			t.Fatalf("%s: an admit carries reason %q", name, got.Reason)
		}
	} else if got.Reason == "" || got.Detail == "" {
		t.Fatalf("%s: a refusal without reason or detail: %+v", name, got)
	}
}

// TestSF_LN_02_OpenPRBranch: an open pull request for the candidate's work
// (its issue or its epic) makes the lane run on that pull request's branch,
// the lowest number winning, even when the open-PR cap is reached.
func TestSF_LN_02_OpenPRBranch(t *testing.T) {
	green := BaseState{Branch: "main", CI: CISuccess}
	match := LaneLaunchPull{Number: 42, HeadRef: "row/7-work", Issues: []int{7}, Continuable: true}
	tests := []struct {
		name  string
		pulls []LaneLaunchPull
		c     LaneLaunchCandidate
		want  LaneLaunchDecision
	}{
		{
			name:  "issue match runs on the PR branch",
			pulls: append(launchPulls(false), match),
			c:     LaneLaunchCandidate{Issue: 7},
			want:  LaneLaunchDecision{Admit: true, Branch: "row/7-work", PullRequest: 42},
		},
		{
			name:  "epic match runs on the PR branch",
			pulls: []LaneLaunchPull{{Number: 55, HeadRef: "row/3-epic", Issues: []int{2, 3}, Continuable: true}},
			c:     LaneLaunchCandidate{Issue: 70, Epic: 3},
			want:  LaneLaunchDecision{Admit: true, Branch: "row/3-epic", PullRequest: 55},
		},
		{
			name: "lowest number wins",
			pulls: []LaneLaunchPull{
				{Number: 61, HeadRef: "row/7-later", Issues: []int{7}, Continuable: true},
				{Number: 44, HeadRef: "row/7-first", Draft: true, Issues: []int{7}, Continuable: true},
				{Number: 52, HeadRef: "row/7-mid", Issues: []int{7}, Continuable: true},
			},
			c:    LaneLaunchCandidate{Issue: 7},
			want: LaneLaunchDecision{Admit: true, Branch: "row/7-first", PullRequest: 44},
		},
		{
			name:  "a match holds at the cap",
			pulls: append(launchPulls(false, false, false), match),
			c:     LaneLaunchCandidate{Issue: 7},
			want:  LaneLaunchDecision{Admit: true, Branch: "row/7-work", PullRequest: 42},
		},
		{
			name:  "no match admits with an empty branch",
			pulls: launchPulls(false),
			c:     LaneLaunchCandidate{Issue: 8},
			want:  LaneLaunchDecision{Admit: true},
		},
		{
			name:  "a zero epic matches nothing",
			pulls: []LaneLaunchPull{{Number: 9, HeadRef: "row/x", Issues: []int{0}, Continuable: true}},
			c:     LaneLaunchCandidate{Issue: 8},
			want:  LaneLaunchDecision{Admit: true},
		},
		{
			name:  "no pulls admits with an empty branch",
			pulls: nil,
			c:     LaneLaunchCandidate{Issue: 8},
			want:  LaneLaunchDecision{Admit: true},
		},
	}
	for _, tt := range tests {
		checkLaneLaunch(t, tt.name, LaneLaunchPolicy{OpenPRCap: 3}, green, tt.pulls, tt.c, tt.want)
	}
}

// TestSF_LN_03_RedBaseAndCap: a red base admits only main-fix work, and the
// open-PR cap (per repository, no default (F11), counting non-draft pulls) refuses
// new work that has no open pull request of its own.
func TestSF_LN_03_RedBaseAndCap(t *testing.T) {
	green := BaseState{Branch: "main", CI: CISuccess}
	red := BaseState{Branch: "main", CI: CIFailure}
	match := LaneLaunchPull{Number: 42, HeadRef: "row/7-work", Issues: []int{7}, Continuable: true}
	tests := []struct {
		name   string
		policy LaneLaunchPolicy
		base   BaseState
		pulls  []LaneLaunchPull
		c      LaneLaunchCandidate
		want   LaneLaunchDecision
	}{
		{
			name:   "red base refuses without main-fix",
			policy: LaneLaunchPolicy{OpenPRCap: 3},
			base:   red,
			c:      LaneLaunchCandidate{Issue: 7, Labels: []string{"bug", "task:ready"}},
			want:   LaneLaunchDecision{Reason: LaneLaunchRedBase},
		},
		{
			name:   "red base refuses even with an open PR for the work",
			policy: LaneLaunchPolicy{OpenPRCap: 3},
			base:   red,
			pulls:  []LaneLaunchPull{match},
			c:      LaneLaunchCandidate{Issue: 7},
			want:   LaneLaunchDecision{Reason: LaneLaunchRedBase},
		},
		{
			name:   "red base admits main-fix",
			policy: LaneLaunchPolicy{OpenPRCap: 3},
			base:   red,
			c:      LaneLaunchCandidate{Issue: 7, Labels: []string{"Main-Fix"}},
			want:   LaneLaunchDecision{Admit: true},
		},
		{
			name:   "red base admits main-fix on its open PR",
			policy: LaneLaunchPolicy{OpenPRCap: 3},
			base:   red,
			pulls:  []LaneLaunchPull{match},
			c:      LaneLaunchCandidate{Issue: 7, Labels: []string{"main-fix"}},
			want:   LaneLaunchDecision{Admit: true, Branch: "row/7-work", PullRequest: 42},
		},
		{
			name:   "custom label admits",
			policy: LaneLaunchPolicy{OpenPRCap: 3, MainFixLabel: "hotfix"},
			base:   red,
			c:      LaneLaunchCandidate{Issue: 7, Labels: []string{"hotfix"}},
			want:   LaneLaunchDecision{Admit: true},
		},
		{
			name:   "custom label refuses the default label",
			policy: LaneLaunchPolicy{OpenPRCap: 3, MainFixLabel: "hotfix"},
			base:   red,
			c:      LaneLaunchCandidate{Issue: 7, Labels: []string{"main-fix"}},
			want:   LaneLaunchDecision{Reason: LaneLaunchRedBase},
		},
		{
			name:   "pending base is not red",
			policy: LaneLaunchPolicy{OpenPRCap: 3},
			base:   BaseState{CI: CIPending},
			c:      LaneLaunchCandidate{Issue: 7},
			want:   LaneLaunchDecision{Admit: true},
		},
		{
			name:   "three non-draft PRs refuse at a cap of 3",
			policy: LaneLaunchPolicy{OpenPRCap: 3},
			base:   green,
			pulls:  launchPulls(false, false, false),
			c:      LaneLaunchCandidate{Issue: 7},
			want:   LaneLaunchDecision{Reason: LaneLaunchOpenPRCap},
		},
		{
			name:   "two non-draft and one draft admit",
			policy: LaneLaunchPolicy{OpenPRCap: 3},
			base:   green,
			pulls:  launchPulls(false, true, false),
			c:      LaneLaunchCandidate{Issue: 7},
			want:   LaneLaunchDecision{Admit: true},
		},
		{
			name:   "cap one refuses with one open PR",
			policy: LaneLaunchPolicy{OpenPRCap: 1},
			base:   green,
			pulls:  launchPulls(false),
			c:      LaneLaunchCandidate{Issue: 7},
			want:   LaneLaunchDecision{Reason: LaneLaunchOpenPRCap},
		},
		{
			name:   "cap one admits with only a draft",
			policy: LaneLaunchPolicy{OpenPRCap: 1},
			base:   green,
			pulls:  launchPulls(true),
			c:      LaneLaunchCandidate{Issue: 7},
			want:   LaneLaunchDecision{Admit: true},
		},
		{
			name:   "main-fix on a red base still meets the cap",
			policy: LaneLaunchPolicy{OpenPRCap: 3},
			base:   red,
			pulls:  launchPulls(false, false, false),
			c:      LaneLaunchCandidate{Issue: 7, Labels: []string{"main-fix"}},
			want:   LaneLaunchDecision{Reason: LaneLaunchOpenPRCap},
		},
	}
	for _, tt := range tests {
		checkLaneLaunch(t, tt.name, tt.policy, tt.base, tt.pulls, tt.c, tt.want)
	}

	// F11: the cap has no default; zero or negative fails closed.
	for _, limit := range []int{0, -1} {
		if _, err := GateLaneLaunch(LaneLaunchPolicy{OpenPRCap: limit}, green, nil, LaneLaunchCandidate{Issue: 7}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("OpenPRCap %d: err = %v, want ErrInvalidInput", limit, err)
		}
	}
}

// TestSF_LN_03_LaneLaunchPolicyFor: the launch policy's cap is the binding's
// per-repository OpenPRCap (F11), and the main-fix label is the default one.
func TestSF_LN_03_LaneLaunchPolicyFor(t *testing.T) {
	binding := testBinding()
	binding.OpenPRCap = 5
	policy, err := LaneLaunchPolicyFor(binding)
	if err != nil {
		t.Fatalf("LaneLaunchPolicyFor: %v", err)
	}
	if policy.OpenPRCap != 5 || policy.MainFixLabel != DefaultMainFixLabel {
		t.Fatalf("policy = %+v, want OpenPRCap 5 and label %q", policy, DefaultMainFixLabel)
	}
	if _, err := LaneLaunchPolicyFor(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nil binding: err = %v, want ErrInvalidInput", err)
	}
}

// TestSF_LN_02_OnlyContinuablePullsGiveTheBranch: a pull request that is not
// continuable (a fork's, an outsider's, or one on a reserved branch) is never
// the branch a lane runs on, even when it closes the work and has the lowest
// number; it still counts toward the cap.
func TestSF_LN_02_OnlyContinuablePullsGiveTheBranch(t *testing.T) {
	green := BaseState{Branch: "main", CI: CISuccess}
	outside := LaneLaunchPull{Number: 10, HeadRef: "main", Issues: []int{7}}
	ours := LaneLaunchPull{Number: 42, HeadRef: "row/7-work", Issues: []int{7}, Continuable: true}
	checkLaneLaunch(t, "an outside pull alone gives no branch", LaneLaunchPolicy{OpenPRCap: 3}, green,
		[]LaneLaunchPull{outside}, LaneLaunchCandidate{Issue: 7}, LaneLaunchDecision{Admit: true})
	checkLaneLaunch(t, "the factory's pull wins over a lower outside one", LaneLaunchPolicy{OpenPRCap: 3}, green,
		[]LaneLaunchPull{outside, ours}, LaneLaunchCandidate{Issue: 7}, LaneLaunchDecision{Admit: true, Branch: "row/7-work", PullRequest: 42})
	checkLaneLaunch(t, "an outside pull counts toward the cap", LaneLaunchPolicy{OpenPRCap: 1}, green,
		[]LaneLaunchPull{outside}, LaneLaunchCandidate{Issue: 7}, LaneLaunchDecision{Reason: LaneLaunchOpenPRCap})
}

func TestLaneLaunchPullsFrom(t *testing.T) {
	repo := RepoRef{Owner: "acme", Repo: "api"}
	src := LaneLaunchSource{Repo: repo, Identities: []string{" Agent-API ", ""}, ReservedBranches: []string{"main", "release/1.x", " "}}
	if got := LaneLaunchPullsFrom(nil, src); got != nil {
		t.Fatalf("nil pulls = %+v, want nil", got)
	}
	ours := func(n int, head string) ForgePullRequest {
		return ForgePullRequest{Number: n, State: "open", HeadRef: head, HeadRepo: RepoRef{Owner: "ACME", Repo: "api"}, Author: "agent-api"}
	}
	draft := ours(5, "row/7-work")
	draft.Draft, draft.Title, draft.Body = true, "Closes #99", "Closes #7\nfixes #8 and refs #9"
	closed, merged := ours(3, "row/closed"), ours(4, "row/merged")
	closed.State, closed.Body = "closed", "Closes #7"
	merged.Merged, merged.Body = true, "Closes #7"
	upper := ours(6, "row/x")
	upper.State, upper.Body = "OPEN", "nothing closes here"
	fork := ours(11, "row/7-fork")
	fork.HeadRepo = RepoRef{Owner: "mallory", Repo: "api"}
	noHead := ours(12, "row/7-gone")
	noHead.HeadRepo = RepoRef{}
	outsider := ours(13, "row/7-outsider")
	outsider.Author = "mallory"
	anonymous := ours(14, "row/7-anon")
	anonymous.Author = ""
	defaultBranch, protected, blank, spaced := ours(15, "main"), ours(16, "release/1.x"), ours(17, ""), ours(18, " row/7 ")

	got := LaneLaunchPullsFrom([]ForgePullRequest{draft, closed, merged, upper, fork, noHead, outsider, anonymous,
		defaultBranch, protected, blank, spaced}, src)
	want := map[int]bool{5: true, 6: true, 11: false, 12: false, 13: false, 14: false, 15: false, 16: false, 17: false, 18: false}
	if len(got) != len(want) {
		t.Fatalf("got %d pulls, want %d: %+v", len(got), len(want), got)
	}
	for _, pull := range got {
		continuable, ok := want[pull.Number]
		if !ok {
			t.Fatalf("pull #%d should have been dropped", pull.Number)
		}
		if pull.Continuable != continuable {
			t.Fatalf("pull #%d continuable = %v, want %v", pull.Number, pull.Continuable, continuable)
		}
	}
	want0 := LaneLaunchPull{Number: 5, HeadRef: "row/7-work", Draft: true, Issues: []int{7, 8}, Continuable: true}
	if !reflect.DeepEqual(got[0], want0) {
		t.Fatalf("pull 0 = %+v, want %+v", got[0], want0)
	}
	if got[1].Number != 6 || got[1].HeadRef != "row/x" || got[1].Draft || len(got[1].Issues) != 0 {
		t.Fatalf("pull 1 = %+v, want #6 on row/x, not draft, no issues", got[1])
	}

	// No identity configured: nothing is continued, everything still counts.
	for _, pull := range LaneLaunchPullsFrom([]ForgePullRequest{draft, upper}, LaneLaunchSource{Repo: repo}) {
		if pull.Continuable {
			t.Fatalf("pull #%d continuable with no factory identity", pull.Number)
		}
	}
}
