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
	"strings"
	"testing"
)

// aiNativeBinding is testBinding with every link of the artifact chain on.
func aiNativeBinding() *ProjectBinding {
	b := testBinding()
	b.Profile = ProfileAINative
	b.Verification = []string{"make test"}
	b.Reviewer = ReviewerConfig{Agent: testReviewerAgent, Login: fakeReviewerLogin, TokenSecretRef: "reviewer-tok"}
	b.Review.RequireIndependentReviewer = true
	b.Review.RequireGreenChecks = true
	b.Readiness.RequireAcceptanceCriteria = true
	b.Readiness.SkipDependencies = false
	return b
}

// TestProjectBinding_Validate_UnknownTierRefused refuses a tier nobody
// defined, under both profiles, and admits each defined one and the empty one.
func TestProjectBinding_Validate_UnknownTierRefused(t *testing.T) {
	for _, profile := range []SDLCProfile{ProfileStandard, ProfileAINative} {
		for _, tier := range []AutonomyTier{"", AutonomyReview, AutonomyMerge, AutonomyProduction} {
			b := aiNativeBinding()
			b.Profile = profile
			b.Autonomy = tier
			if err := b.Validate(); err != nil {
				t.Errorf("profile %q, tier %q: %v", profile, tier, err)
			}
		}
		for _, tier := range []AutonomyTier{"deploy", "Merge", " merge", "merge "} {
			b := aiNativeBinding()
			b.Profile = profile
			b.Autonomy = tier
			err := b.Validate()
			var invalid *InvalidInputError
			if !errors.As(err, &invalid) || invalid.Field != "autonomy" {
				t.Errorf("profile %q, tier %q: %v, want an autonomy refusal", profile, tier, err)
			}
		}
	}
}

// TestProjectBinding_AutonomyAbsentReadsAsBefore reads a record stored before
// the field existed, and writes none for a binding without a tier.
func TestProjectBinding_AutonomyAbsentReadsAsBefore(t *testing.T) {
	raw, err := json.Marshal(aiNativeBinding())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "autonomy") {
		t.Fatalf("a binding without a tier wrote one: %s", raw)
	}
	var stored ProjectBinding
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Autonomy != "" || stored.Validate() != nil {
		t.Fatalf("autonomy = %q, validate = %v", stored.Autonomy, stored.Validate())
	}
}

// allHooks is a HookConfig with every setting on.
func allHooks() HookConfig {
	return HookConfig{
		Format:    []string{"make fmt", "gofmt -l ."},
		Lint:      []string{"make lint"},
		BugLabels: []string{"bug"},
		TestPaths: []string{"test/"},
	}
}

func TestProjectBinding_Validate_BlankHookCommandRefused(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hooks HookConfig
		field string
	}{
		{"format empty first", HookConfig{Format: []string{"", "make fmt"}}, "hooks.format[0]"},
		{"format empty second", HookConfig{Format: []string{"make fmt", ""}}, "hooks.format[1]"},
		{"format whitespace first", HookConfig{Format: []string{" \t", "make fmt"}}, "hooks.format[0]"},
		{"format whitespace second", HookConfig{Format: []string{"make fmt", " \t"}}, "hooks.format[1]"},
		{"lint empty first", HookConfig{Lint: []string{"", "make lint"}}, "hooks.lint[0]"},
		{"lint empty second", HookConfig{Lint: []string{"make lint", ""}}, "hooks.lint[1]"},
		{"lint whitespace first", HookConfig{Lint: []string{" \n", "make lint"}}, "hooks.lint[0]"},
		{"lint whitespace second", HookConfig{Lint: []string{"make lint", " \n"}}, "hooks.lint[1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, b := range []*ProjectBinding{testBinding(), aiNativeBinding()} {
				b.Hooks = tc.hooks
				err := b.Validate()
				var invalid *InvalidInputError
				if !errors.As(err, &invalid) || invalid.Field != tc.field {
					t.Fatalf("profile %q: Validate() = %v, want an InvalidInputError on %s", b.Profile, err, tc.field)
				}
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("errors.Is(%v, ErrInvalidInput) = false", err)
				}
			}
		})
	}
}

func TestProjectBinding_Validate_NoHooksKeepsTodaysBehaviour(t *testing.T) {
	for name, binding := range map[string]func() *ProjectBinding{
		"no profile": testBinding,
		"ai-native":  aiNativeBinding,
	} {
		t.Run(name, func(t *testing.T) {
			b := binding()
			if err := b.Validate(); err != nil {
				t.Fatalf("Validate() without hooks = %v, want nil", err)
			}
			b.Hooks = allHooks()
			if err := b.Validate(); err != nil {
				t.Fatalf("Validate() with every hook = %v, want nil", err)
			}
		})
	}
}

func TestSDLCProfile_StandardValidatesAsBefore(t *testing.T) {
	b := testBinding()
	b.Profile = ProfileStandard
	if err := b.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
}

func TestSDLCProfile_AnUnknownProfileIsRefused(t *testing.T) {
	b := testBinding()
	b.Profile = "yolo"
	err := b.Validate()
	var invalid *InvalidInputError
	if !errors.As(err, &invalid) || invalid.Field != "profile" {
		t.Fatalf("Validate() = %v, want an InvalidInputError on profile", err)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("errors.Is(%v, ErrInvalidInput) = false", err)
	}
}

func TestSDLCProfile_AINativeAcceptsACompleteChain(t *testing.T) {
	b := aiNativeBinding()
	if err := b.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
	for _, link := range b.ArtifactChain() {
		if !link.Enabled {
			t.Errorf("link %s (%s) is off on a complete ai-native binding", link.Stage, link.Setting)
		}
	}
}

// SF-TR-01: merge trains are retired with their merge_train setting. A binding
// stored before the setting went still decodes and validates, drops the
// setting when it is written back, and the chain has no train link.
func TestSDLCProfile_RetiredTrainSettingIsGone(t *testing.T) {
	stored, err := json.Marshal(aiNativeBinding())
	if err != nil {
		t.Fatal(err)
	}
	var withTrain map[string]any
	if err := json.Unmarshal(stored, &withTrain); err != nil {
		t.Fatal(err)
	}
	withTrain["merge_train"] = map[string]any{"disabled": true, "max_size": 7}
	if stored, err = json.Marshal(withTrain); err != nil {
		t.Fatal(err)
	}
	var b ProjectBinding
	if err := json.Unmarshal(stored, &b); err != nil {
		t.Fatalf("decode a binding stored with merge_train: %v", err)
	}
	if err := b.Validate(); err != nil {
		t.Fatalf("Validate() of a binding stored with merge_train = %v, want nil", err)
	}
	written, err := json.Marshal(&b)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(written, &back); err != nil {
		t.Fatal(err)
	}
	if _, ok := back["merge_train"]; ok {
		t.Fatalf("the binding wrote the retired merge_train back")
	}
	for _, link := range b.ArtifactChain() {
		if link.Setting == "merge_train" {
			t.Fatalf("chain still has a merge_train link at %s", link.Stage)
		}
	}
}

func TestSDLCProfile_AINativeRefusesEachLinkLeftOff(t *testing.T) {
	cases := []struct {
		name  string
		field string
		stage ArtifactStage
		mut   func(*ProjectBinding)
	}{
		{"no verification", "verification", StageVerification, func(b *ProjectBinding) { b.Verification = nil }},
		{"no counting reviewer", "reviewer", StageReview, func(b *ProjectBinding) {
			b.Reviewer = ReviewerConfig{}
			b.Reviewers = nil
		}},
		{"dependent reviewer", "review.require_independent_reviewer", StageReview, func(b *ProjectBinding) { b.Review.RequireIndependentReviewer = false }},
		{"red checks", "review.require_green_checks", StageChecks, func(b *ProjectBinding) { b.Review.RequireGreenChecks = false }},
		{"no acceptance criteria", "readiness.require_acceptance_criteria", StageIssue, func(b *ProjectBinding) { b.Readiness.RequireAcceptanceCriteria = false }},
		{"dependencies skipped", "readiness.skip_dependencies", StageIssue, func(b *ProjectBinding) { b.Readiness.SkipDependencies = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := aiNativeBinding()
			tc.mut(b)
			err := b.Validate()
			var conflict *ProfileConflictError
			if !errors.As(err, &conflict) {
				t.Fatalf("Validate() = %v, want a ProfileConflictError", err)
			}
			if conflict.Field != tc.field || conflict.Stage != tc.stage || conflict.Profile != ProfileAINative {
				t.Fatalf("conflict = %+v, want field %q stage %q", conflict, tc.field, tc.stage)
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("errors.Is(%v, ErrInvalidInput) = false", err)
			}
		})
	}
}

func TestProjectBinding_ArtifactChainIsOrderedAndNamesItsSettings(t *testing.T) {
	want := []ChainLink{
		{Stage: StageIssue, Setting: "readiness"},
		{Stage: StagePlan, Setting: "profile"},
		{Stage: StageBranch, Setting: "strategy"},
		{Stage: StageCommit, Setting: "worker"},
		{Stage: StageVerification, Setting: "verification"},
		{Stage: StagePullRequest, Setting: "strategy"},
		{Stage: StageReview, Setting: "reviewer"},
		{Stage: StageChecks, Setting: "review.require_green_checks"},
		{Stage: StageMerge, Setting: "strategy"},
		{Stage: StageIssueClosed, Setting: "forge"},
	}
	b := aiNativeBinding()
	chain := b.ArtifactChain()
	if len(chain) != len(want) {
		t.Fatalf("chain has %d links, want %d", len(chain), len(want))
	}
	for i, link := range chain {
		if link.Stage != want[i].Stage || link.Setting != want[i].Setting {
			t.Errorf("link %d = %s/%s, want %s/%s", i, link.Stage, link.Setting, want[i].Stage, want[i].Setting)
		}
	}

	b.Review.RequireGreenChecks = false
	for _, link := range b.ArtifactChain() {
		if link.Stage == StageChecks && link.Enabled {
			t.Errorf("link %s is on after its setting was turned off", link.Stage)
		}
	}

	var nilBinding *ProjectBinding
	if got := nilBinding.ArtifactChain(); got != nil {
		t.Fatalf("nil binding chain = %v, want nil", got)
	}
}

// The plan link follows the issue, and the profile alone turns it on.
func TestArtifactChain_AINativeCarriesThePlanLink(t *testing.T) {
	for profile, enabled := range map[SDLCProfile]bool{ProfileAINative: true, ProfileStandard: false} {
		b := aiNativeBinding()
		b.Profile = profile
		chain := b.ArtifactChain()
		want := ChainLink{Stage: StagePlan, Setting: "profile", Enabled: enabled}
		if chain[0].Stage != StageIssue || chain[1] != want {
			t.Errorf("profile %q: chain starts %+v, want the issue then %+v", profile, chain[:2], want)
		}
	}
}
