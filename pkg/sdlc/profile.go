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
	"slices"
	"strconv"
)

// SDLCProfile names the profile a binding is held to.
//
// The standard profile holds a binding to the field rules alone. The
// ai-native profile also refuses a binding that leaves any link of the
// factory's artifact chain off.
type SDLCProfile string

const (
	// ProfileStandard is the empty profile: the field rules alone.
	ProfileStandard SDLCProfile = ""

	// ProfileAINative refuses a binding that leaves any link of the
	// artifact chain off. Under it every change lands through a pull
	// request: a strategy's direct-push carve-out does not apply.
	ProfileAINative SDLCProfile = "ai-native"
)

// AutonomyTier names how far the pipeline takes a project's reviewed change on
// its own. A tier only narrows: none lets the pipeline do more than a binding
// without one.
type AutonomyTier string

const (
	// AutonomyReview stops at the reviewed pull request, which is left open
	// for a person to merge. Every change goes through a pull request: a
	// strategy's direct-push carve-out does not apply.
	AutonomyReview AutonomyTier = "review"

	// AutonomyMerge merges the reviewed pull request, as a binding without a
	// tier does.
	AutonomyMerge AutonomyTier = "merge"

	// AutonomyProduction merges, then waits for a ruler to authorize the
	// merged commit for production (StepProduction). Every change goes
	// through a pull request, so there is a merged commit to authorize.
	AutonomyProduction AutonomyTier = "production"
)

// Validate refuses a tier that is not a defined one. The empty tier is valid
// and behaves as AutonomyMerge.
func (t AutonomyTier) Validate() error {
	switch t {
	case "", AutonomyReview, AutonomyMerge, AutonomyProduction:
		return nil
	}
	return &InvalidInputError{
		Field:   "autonomy",
		Message: "unknown autonomy tier " + strconv.Quote(string(t)) + "; the known tiers are \"review\", \"merge\" and \"production\", and empty merges",
	}
}

// merges reports whether the pipeline merges the reviewed pull request. Only
// the empty tier and the two that name the merge do: an unknown tier, which
// Validate refuses, merges nothing.
func (t AutonomyTier) merges() bool {
	return t == "" || t == AutonomyMerge || t == AutonomyProduction
}

// requiresPullRequest reports whether the tier takes a strategy's direct-push
// carve-out away: review would otherwise land a change nobody merged, and
// production would have no merged commit to authorize.
func (t AutonomyTier) requiresPullRequest() bool {
	return !t.merges() || t == AutonomyProduction
}

// ArtifactStage names one link of the factory's artifact chain.
type ArtifactStage string

// The artifact chain, in the order a change passes through it.
const (
	// StageIssue is the issue the work starts from.
	StageIssue ArtifactStage = "issue"
	// StagePlan is the epic's plan, in the first commit of its branch.
	StagePlan ArtifactStage = "plan"
	// StageBranch is the branch the work is cut on.
	StageBranch ArtifactStage = "branch"
	// StageCommit is the worker's signed commit.
	StageCommit ArtifactStage = "commit"
	// StageVerification is the binding's verification commands.
	StageVerification ArtifactStage = "verification"
	// StagePullRequest is the pull request that offers the change.
	StagePullRequest ArtifactStage = "pull_request"
	// StageReview is the review that decides whether it may land.
	StageReview ArtifactStage = "review"
	// StageChecks is the forge's checks on the head.
	StageChecks ArtifactStage = "checks"
	// StageMerge is the merge itself.
	StageMerge ArtifactStage = "merge"
	// StageIssueClosed is the issue closed by the merge.
	StageIssueClosed ArtifactStage = "issue_closed"
)

// ChainLink is one link of a binding's artifact chain: the stage, the
// binding setting that governs it, and whether that setting has it on.
type ChainLink struct {
	Stage   ArtifactStage `json:"stage"`
	Setting string        `json:"setting"`
	Enabled bool          `json:"enabled"`
}

// ArtifactChain returns the binding's artifact chain in stage order. A nil
// binding has none.
func (b *ProjectBinding) ArtifactChain() []ChainLink {
	if b == nil {
		return nil
	}
	_, counting := b.CountingReviewer()
	return []ChainLink{
		{Stage: StageIssue, Setting: "readiness", Enabled: b.Readiness.RequireAcceptanceCriteria && !b.Readiness.SkipDependencies},
		{Stage: StagePlan, Setting: "profile", Enabled: b.Profile == ProfileAINative},
		{Stage: StageBranch, Setting: "strategy", Enabled: true},
		{Stage: StageCommit, Setting: "worker", Enabled: true},
		{Stage: StageVerification, Setting: "verification", Enabled: len(b.Verification) > 0},
		{Stage: StagePullRequest, Setting: "strategy", Enabled: true},
		{Stage: StageReview, Setting: "reviewer", Enabled: counting || b.Review.RequiredApprovals > 0},
		{Stage: StageChecks, Setting: "review.require_green_checks", Enabled: b.Review.RequireGreenChecks},
		{Stage: StageMerge, Setting: "strategy", Enabled: true},
		{Stage: StageIssueClosed, Setting: "forge", Enabled: true},
	}
}

// CountingReviewer answers the first reviewer profile whose verdict counts
// toward merge, if the binding has one.
func (b *ProjectBinding) CountingReviewer() (ReviewerProfile, bool) {
	if b == nil {
		return ReviewerProfile{}, false
	}
	for _, profile := range b.ReviewerProfiles() {
		if profile.Counts {
			return profile, true
		}
	}
	return ReviewerProfile{}, false
}

// profileRule is one setting the ai-native profile requires.
type profileRule struct {
	stage ArtifactStage
	field string
	want  string
	ok    func(*ProjectBinding) bool
}

// aiNativeRules are the ai-native profile's rules, checked in order; the
// first that fails is the one reported.
var aiNativeRules = []profileRule{
	{StageVerification, "verification", "at least one verification command", func(b *ProjectBinding) bool { return len(b.Verification) > 0 }},
	{StageReview, "reviewer", "a reviewer profile whose verdict counts toward merge", func(b *ProjectBinding) bool { _, ok := b.CountingReviewer(); return ok }},
	{StageReview, "review.require_independent_reviewer", "true", func(b *ProjectBinding) bool { return b.Review.RequireIndependentReviewer }},
	{StageChecks, "review.require_green_checks", "true", func(b *ProjectBinding) bool { return b.Review.RequireGreenChecks }},
	{StageIssue, "readiness.require_acceptance_criteria", "true", func(b *ProjectBinding) bool { return b.Readiness.RequireAcceptanceCriteria }},
	{StageIssue, "readiness.skip_dependencies", "false", func(b *ProjectBinding) bool { return !b.Readiness.SkipDependencies }},
}

// validateProfile refuses an unknown autonomy tier or profile, and a binding
// whose settings leave a link of its profile's artifact chain off. The tier is
// checked first, because every profile carries one.
func (b *ProjectBinding) validateProfile() error {
	if err := b.Autonomy.Validate(); err != nil {
		return err
	}
	switch b.Profile {
	case ProfileStandard:
		return nil
	case ProfileAINative:
	default:
		return &InvalidInputError{
			Field:   "profile",
			Message: "unknown profile " + strconv.Quote(string(b.Profile)) + "; the known profiles are \"ai-native\" and the empty standard profile",
		}
	}
	if !slices.Contains(b.Profile.AdmittedStrategies(), b.Strategy) {
		return &ProfileStrategyRefusedError{Profile: b.Profile, Strategy: b.Strategy, Admitted: b.Profile.AdmittedStrategies()}
	}
	for _, rule := range aiNativeRules {
		if !rule.ok(b) {
			return &ProfileConflictError{Profile: b.Profile, Stage: rule.stage, Field: rule.field, Want: rule.want}
		}
	}
	return nil
}

// AdmittedStrategies names the branching strategies a profile admits, its
// default first (owner decision F4 (a)): the ai-native profile admits
// github-flow, then trunk-based. The standard profile returns nil, meaning
// any registered strategy.
func (p SDLCProfile) AdmittedStrategies() []string {
	if p == ProfileAINative {
		return []string{GitHubFlowName, TrunkBasedName}
	}
	return nil
}

// ResolveStrategy returns the strategy a binding under the profile runs. A
// profile that admits strategies gives a blank name its default and refuses
// a name outside the ones it admits with a *ProfileStrategyRefusedError.
// Without such a profile the name is returned unchanged: no strategy is a
// default, and the registry lookup at Validate decides.
func (p SDLCProfile) ResolveStrategy(name string) (string, error) {
	admitted := p.AdmittedStrategies()
	if len(admitted) == 0 {
		return name, nil
	}
	if name == "" {
		return admitted[0], nil
	}
	if !slices.Contains(admitted, name) {
		return "", &ProfileStrategyRefusedError{Profile: p, Strategy: name, Admitted: admitted}
	}
	return name, nil
}
