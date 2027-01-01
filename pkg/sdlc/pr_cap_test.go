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
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

// openPulls returns n open, non-draft, unmerged pull requests numbered from
// first.
func openPulls(first, n int) []ForgePullRequest {
	pulls := make([]ForgePullRequest, 0, n)
	for i := 0; i < n; i++ {
		pulls = append(pulls, ForgePullRequest{Number: first + i, State: "open"})
	}
	return pulls
}

func TestSF_TR_01_CountsOpenNonDraft(t *testing.T) {
	pulls := []ForgePullRequest{
		{Number: 1, State: "open"},
		{Number: 2, State: "OPEN"},
		{Number: 3, State: "Open"},
		{Number: 4, State: "open", Draft: true},
		{Number: 5, State: "closed", Merged: true},
		{Number: 6, State: "closed"},
		{Number: 7, State: "open", Merged: true},
		{Number: 8, State: ""},
	}
	if got, want := CountOpenNonDraftPRs(pulls), 3; got != want {
		t.Fatalf("CountOpenNonDraftPRs = %d, want %d", got, want)
	}
	if got := CountOpenNonDraftPRs(nil); got != 0 {
		t.Fatalf("CountOpenNonDraftPRs(nil) = %d, want 0", got)
	}
}

func TestSF_TR_01_HoldDraftAtCap(t *testing.T) {
	for _, n := range []int{3, 110} {
		policy := OpenPRCapPolicy{Cap: n}
		tests := []struct {
			name      string
			pulls     []ForgePullRequest
			promoting int
			want      bool
		}{
			{name: "below cap", pulls: openPulls(1, n-1), want: false},
			{name: "at cap", pulls: openPulls(1, n), want: true},
			{name: "above cap", pulls: openPulls(1, n+1), want: true},
			{
				name:  "drafts do not count",
				pulls: append(openPulls(1, n-1), ForgePullRequest{Number: 9000, State: "open", Draft: true}),
				want:  false,
			},
			{
				// The pull being promoted is already listed as open and
				// non-draft: it is not counted against itself.
				name:      "promoting not counted against itself",
				pulls:     openPulls(1, n),
				promoting: 1,
				want:      false,
			},
			{
				name:      "promoting a listed draft at cap",
				pulls:     append(openPulls(1, n), ForgePullRequest{Number: 9000, State: "open", Draft: true}),
				promoting: 9000,
				want:      true,
			},
		}
		for _, tc := range tests {
			got, err := HoldDraftAtOpenPRCap(policy, tc.pulls, tc.promoting)
			if err != nil {
				t.Fatalf("cap %d, %s: unexpected error %v", n, tc.name, err)
			}
			if got != tc.want {
				t.Errorf("cap %d, %s: hold = %v, want %v", n, tc.name, got, tc.want)
			}
		}
	}

	for _, c := range []int{0, -1} {
		hold, err := HoldDraftAtOpenPRCap(OpenPRCapPolicy{Cap: c}, nil, 0)
		var inv *InvalidInputError
		if !errors.As(err, &inv) {
			t.Fatalf("cap %d: err = %v, want *InvalidInputError", c, err)
		}
		if !hold {
			t.Errorf("cap %d: hold = false, want true (fails closed)", c)
		}
	}
}

// TestSF_TR_01_TheCapIsTheBindingsSetting: the number the gate reads is the
// repository's own binding setting, never a constant, so two repositories
// with different caps answer the same open pull requests differently.
func TestSF_TR_01_TheCapIsTheBindingsSetting(t *testing.T) {
	tight, roomy := testBinding(), testBinding()
	tight.OpenPRCap, roomy.OpenPRCap = 3, 5
	pulls := openPulls(1, 4)

	if hold, err := HoldDraftAtOpenPRCap(tight.OpenPRCapPolicy(), pulls, 0); err != nil || !hold {
		t.Fatalf("cap 3 with 4 open: hold = %v, err = %v; want a hold", hold, err)
	}
	if hold, err := HoldDraftAtOpenPRCap(roomy.OpenPRCapPolicy(), pulls, 0); err != nil || hold {
		t.Fatalf("cap 5 with 4 open: hold = %v, err = %v; want no hold", hold, err)
	}

	// A binding with no cap has no number to fall back to: the gate holds
	// and names the binding's field.
	unset := testBinding()
	unset.OpenPRCap = 0
	hold, err := HoldDraftAtOpenPRCap(unset.OpenPRCapPolicy(), nil, 0)
	var invalid *InvalidInputError
	if !hold || !errors.As(err, &invalid) || invalid.Field != "open_pr_cap" {
		t.Fatalf("no cap: hold = %v, err = %v; want a hold refused on open_pr_cap", hold, err)
	}
	if got := (*ProjectBinding)(nil).OpenPRCapPolicy(); got != (OpenPRCapPolicy{}) {
		t.Fatalf("nil binding policy = %+v, want the zero policy", got)
	}
}

// TestSF_TR_01_TheCapIsStoredAsOpenPRCap: the setting is the binding's
// `open_pr_cap` key, and a binding stored before the key existed decodes
// with no cap and is refused until it names one: no default is filled in.
func TestSF_TR_01_TheCapIsStoredAsOpenPRCap(t *testing.T) {
	binding := testBinding()
	binding.OpenPRCap = 3
	raw, err := json.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["open_pr_cap"] != float64(3) {
		t.Fatalf("open_pr_cap = %v, want 3 in %s", fields["open_pr_cap"], raw)
	}

	delete(fields, "open_pr_cap")
	old, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	var stored ProjectBinding
	if err := json.Unmarshal(old, &stored); err != nil {
		t.Fatalf("a binding stored before the cap does not decode: %v", err)
	}
	if stored.OpenPRCap != 0 {
		t.Fatalf("decoded cap = %d, want 0: no default is filled in", stored.OpenPRCap)
	}
	var invalid *InvalidInputError
	if err := stored.Validate(); !errors.As(err, &invalid) || invalid.Field != "open_pr_cap" {
		t.Fatalf("Validate = %v, want a refusal on open_pr_cap", err)
	}
}

func TestSF_TR_07_BehindBranchTakesMainByMerge(t *testing.T) {
	repo := RepoRef{Owner: "acme", Repo: "widgets"}
	base := ForgePullRequest{
		Number:    42,
		State:     "open",
		HeadRef:   "row/42-feature",
		HeadSHA:   "abc123",
		BaseRef:   "main",
		HeadRepo:  RepoRef{Owner: "ACME", Repo: "Widgets"},
		Mergeable: true,
		Labels:    []string{"epic"},
	}

	t.Run("behind or conflicting takes a merge of main", func(t *testing.T) {
		cases := []struct {
			name      string
			behind    bool
			mergeable bool
		}{
			{"behind", true, true},
			{"conflicting", false, false},
			{"behind and conflicting", true, false},
		}
		for _, tc := range cases {
			pr := base
			pr.Labels = append([]string(nil), base.Labels...)
			pr.Mergeable = tc.mergeable
			before := pr
			before.Labels = append([]string(nil), pr.Labels...)

			step, err := PlanBranchUpdate(repo, "main", pr, tc.behind)
			if err != nil {
				t.Fatalf("%s: unexpected error %v", tc.name, err)
			}
			if step == nil {
				t.Fatalf("%s: step = nil, want a back-merge step", tc.name)
			}
			if step.Kind != StepBackMerge {
				t.Errorf("%s: Kind = %q, want %q", tc.name, step.Kind, StepBackMerge)
			}
			if step.Source != "main" || step.Target != "row/42-feature" {
				t.Errorf("%s: Source, Target = %q, %q; want main, row/42-feature", tc.name, step.Source, step.Target)
			}
			if want := "Merge main into row/42-feature"; step.Title != want {
				t.Errorf("%s: Title = %q, want %q", tc.name, step.Title, want)
			}
			if !reflect.DeepEqual(pr, before) {
				t.Errorf("%s: input pull request modified: %+v, want %+v", tc.name, pr, before)
			}
		}
	})

	t.Run("up to date and mergeable needs nothing", func(t *testing.T) {
		step, err := PlanBranchUpdate(repo, "main", base, false)
		if err != nil || step != nil {
			t.Fatalf("PlanBranchUpdate = %+v, %v; want nil, nil", step, err)
		}
	})

	t.Run("refused inputs", func(t *testing.T) {
		mod := func(f func(*ForgePullRequest)) ForgePullRequest {
			pr := base
			f(&pr)
			return pr
		}
		cases := []struct {
			name       string
			repo       RepoRef
			mainBranch string
			pr         ForgePullRequest
		}{
			{"closed", repo, "main", mod(func(p *ForgePullRequest) { p.State = "closed" })},
			{"merged", repo, "main", mod(func(p *ForgePullRequest) { p.Merged = true })},
			{"empty main", repo, "", base},
			{"empty head ref", repo, "main", mod(func(p *ForgePullRequest) { p.HeadRef = "" })},
			{"head in a fork", repo, "main", mod(func(p *ForgePullRequest) { p.HeadRepo = RepoRef{Owner: "other", Repo: "widgets"} })},
			{"head in another repo", repo, "main", mod(func(p *ForgePullRequest) { p.HeadRepo = RepoRef{Owner: "acme", Repo: "gadgets"} })},
			{"zero head repo", repo, "main", mod(func(p *ForgePullRequest) { p.HeadRepo = RepoRef{} })},
			{"zero repo", RepoRef{}, "main", mod(func(p *ForgePullRequest) { p.HeadRepo = RepoRef{} })},
		}
		for _, tc := range cases {
			for _, behind := range []bool{false, true} {
				step, err := PlanBranchUpdate(tc.repo, tc.mainBranch, tc.pr, behind)
				var inv *InvalidInputError
				if !errors.As(err, &inv) {
					t.Errorf("%s (behind=%v): err = %v, want *InvalidInputError", tc.name, behind, err)
				}
				if step != nil {
					t.Errorf("%s (behind=%v): step = %+v, want nil", tc.name, behind, step)
				}
			}
		}
	})
}
