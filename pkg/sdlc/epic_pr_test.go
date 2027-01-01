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
	"reflect"
	"strings"
	"testing"
)

// SF-TR-01: one epic lands from issue/<n>-<slug>, never from a train branch.
func TestSF_TR_01_EpicBranchName(t *testing.T) {
	got, err := EpicBranch(IssueRef{Number: 2362, Title: "Epic PRs and trains"})
	if err != nil {
		t.Fatalf("EpicBranch: %v", err)
	}
	if want := "issue/2362-epic-prs-and-trains"; got != want {
		t.Fatalf("EpicBranch = %q, want %q", got, want)
	}
	if strings.HasPrefix(got, "train/") || strings.HasPrefix(got, "queue/") {
		t.Fatalf("EpicBranch = %q is a train branch, want an issue branch", got)
	}

	_, err = EpicBranch(IssueRef{Number: 0, Title: "x"})
	var inv *InvalidInputError
	if !errors.As(err, &inv) {
		t.Fatalf("EpicBranch(Number 0) err = %v, want *InvalidInputError", err)
	}
}

func epicBodyInput() EpicPRInput {
	return EpicPRInput{
		Epic: IssueRef{Number: 2362, Title: "Epic PRs and trains"},
		Members: []IssueRef{
			{Number: 2400},
			{Number: 1694},
			{Number: 2400},
			{Number: 0},
			{Number: -3},
			{Number: 2362},
		},
		ChangedPaths: []string{
			"pkg/sdlc/epic_pr.go",
			"docs/plans/2362.md",
			"README.md",
			"docs/plans/2362.md",
			"docs/images/flow.svg",
		},
		OpenQuestions: []string{
			"Are train branches retired?",
			"   ",
			"",
			"Who folds member PRs?",
		},
	}
}

// SF-TR-05: the body lists the Closes lines, the docs changed and the open
// questions, deterministically.
func TestSF_TR_05_EpicPRBody(t *testing.T) {
	in := epicBodyInput()
	before := epicBodyInput()

	want := "## Closes\n\n" +
		"Closes #1694\n" +
		"Closes #2362\n" +
		"Closes #2400\n" +
		"\n## Docs changed\n\n" +
		"- README.md\n" +
		"- docs/images/flow.svg\n" +
		"- docs/plans/2362.md\n" +
		"\n## Open questions\n\n" +
		"1. Are train branches retired?\n" +
		"2. Who folds member PRs?\n"

	got := RenderEpicPRBody(in)
	if got != want {
		t.Fatalf("RenderEpicPRBody =\n%s\nwant\n%s", got, want)
	}
	if again := RenderEpicPRBody(in); again != got {
		t.Fatalf("RenderEpicPRBody is not deterministic:\n%s\nvs\n%s", got, again)
	}
	if !reflect.DeepEqual(in, before) {
		t.Fatalf("RenderEpicPRBody modified its input: %+v", in)
	}

	empty := EpicPRInput{
		Epic:          IssueRef{Number: 7, Title: "t"},
		ChangedPaths:  []string{"pkg/a.go", "cmd/b.go"},
		OpenQuestions: []string{" ", ""},
	}
	wantEmpty := "## Closes\n\n" +
		"Closes #7\n" +
		"\n## Docs changed\n\n" +
		"None.\n" +
		"\n## Open questions\n\n" +
		"None.\n"
	if got := RenderEpicPRBody(empty); got != wantEmpty {
		t.Fatalf("RenderEpicPRBody(empty) =\n%s\nwant\n%s", got, wantEmpty)
	}
}

// epicPlanInput is an ai-native epic whose plan can be linked.
func epicPlanInput() EpicPRInput {
	in := epicBodyInput()
	in.Profile, in.Forge, in.RepoURL = ProfileAINative, ForgeGitHub, "https://github.com/acme/widgets"
	in.Base = "main"
	in.HeadSHA = "0123456789abcdef0123456789abcdef01234567"
	in.BackupSHA = in.HeadSHA
	return in
}

// Under ai-native the body links the epic's plan at the head commit by its
// absolute address, in the form the forge serves a file.
func TestRenderEpicPRBody_LinksThePlan(t *testing.T) {
	in := epicPlanInput()
	const file = "0123456789abcdef0123456789abcdef01234567/docs/plans/2362.md"
	for _, tc := range []struct {
		forge      ForgeType
		repo, link string
	}{
		{ForgeGitHub, "https://github.com/acme/widgets/", "https://github.com/acme/widgets/blob/"},
		{ForgeGitea, "http://gitea.test:3000/acme/widgets", "http://gitea.test:3000/acme/widgets/src/commit/"},
		{ForgeGitLab, "https://gitlab.test/acme/widgets/-", "https://gitlab.test/acme/widgets/-/blob/"},
		{ForgeGitLab, "https://gitlab.test/acme/widgets", "https://gitlab.test/acme/widgets/-/blob/"},
	} {
		in.Forge, in.RepoURL = tc.forge, tc.repo
		want := "\n## Plan\n\n[docs/plans/2362.md](" + tc.link + file + ")\n\n## Docs changed\n"
		if got := RenderEpicPRBody(in); !strings.Contains(got, want) {
			t.Errorf("%s: RenderEpicPRBody =\n%s\nwant it to hold\n%s", tc.forge, got, want)
		}
	}
	in.Epic.Number = 0
	if got := RenderEpicPRBody(in); !strings.Contains(got, "\n## Plan\n\nNone.\n") {
		t.Fatalf("RenderEpicPRBody without an epic number =\n%s\nwant no plan", got)
	}
}

// The standard profile asks for no plan, so its body has no plan section.
func TestRenderEpicPRBody_StandardProfileHasNoPlanSection(t *testing.T) {
	for _, profile := range []SDLCProfile{"", ProfileStandard} {
		in := epicPlanInput()
		in.Profile = profile
		if got := RenderEpicPRBody(in); strings.Contains(got, "## Plan") {
			t.Errorf("profile %q: RenderEpicPRBody =\n%s\nwant no plan section", profile, got)
		}
	}
}

// What cannot be a link target makes no link, and the spec refuses it.
func TestEpicPullRequestSpec_RefusesAnUnlinkablePlan(t *testing.T) {
	if _, err := EpicPullRequestSpec(epicPlanInput()); err != nil {
		t.Fatalf("EpicPullRequestSpec(valid): %v", err)
	}
	head := func(sha string) func(*EpicPRInput) {
		return func(in *EpicPRInput) { in.HeadSHA, in.BackupSHA = sha, sha }
	}
	repo := func(address string) func(*EpicPRInput) {
		return func(in *EpicPRInput) { in.RepoURL = address }
	}
	for _, tc := range []struct {
		name, field string
		edit        func(*EpicPRInput)
	}{
		{"head breaks out of the link", "head_sha", head("a) [x](https://evil.test")},
		{"head is a ref", "head_sha", head("main")},
		{"head is short", "head_sha", head("a1b2c3")},
		{"no repository address", "repo_url", repo("")},
		{"relative address", "repo_url", repo("../acme/widgets")},
		{"another scheme", "repo_url", repo("javascript://x/y")},
		{"credential in the address", "repo_url", repo("https://user:pw@github.com/acme/widgets")},
		{"address breaks out of the link", "repo_url", repo("https://github.com/a)b")},
		{"unknown forge", "forge", func(in *EpicPRInput) { in.Forge = "" }},
	} {
		in := epicPlanInput()
		tc.edit(&in)
		_, err := EpicPullRequestSpec(in)
		var invalid *InvalidInputError
		if !errors.As(err, &invalid) || invalid.Field != tc.field {
			t.Errorf("%s: err = %v, want InvalidInputError on %s", tc.name, err, tc.field)
		}
		if got := RenderEpicPRBody(in); !strings.Contains(got, "\n## Plan\n\ndocs/plans/2362.md\n") {
			t.Errorf("%s: RenderEpicPRBody =\n%s\nwant the bare path", tc.name, got)
		}
	}
}

// EpicPR takes the forge's kind from the forge itself.
func TestEpicPR_LinksThePlanForItsForge(t *testing.T) {
	in := epicPlanInput()
	in.Forge = ""
	forge := &epicForge{}
	if _, err := EpicPR(context.Background(), forge, epicRepo, in); err != nil {
		t.Fatalf("EpicPR: %v", err)
	}
	if body := forge.created[0].Body; !strings.Contains(body, "](https://github.com/acme/widgets/blob/"+in.HeadSHA+"/docs/plans/2362.md)") {
		t.Errorf("body =\n%s\nwant the plan linked", body)
	}
}

// SF-TR-05: the epic PR stays draft until it is labelled task:ready.
func TestSF_TR_05_EpicPRDraftUntilLabelled(t *testing.T) {
	cases := []struct {
		name   string
		labels []string
		draft  bool
	}{
		{"no labels", nil, true},
		{"other labels", []string{"code-review", "task:blocked"}, true},
		{"ready", []string{"task:ready"}, false},
		{"ready spaced mixed case", []string{"bug", " Task:Ready "}, false},
	}
	for _, tc := range cases {
		if got := EpicPRIsDraft(tc.labels); got != tc.draft {
			t.Errorf("%s: EpicPRIsDraft(%q) = %v, want %v", tc.name, tc.labels, got, tc.draft)
		}
	}
}

// SF-TR-05: the epic PR inherits code-review from the epic or any member.
func TestSF_TR_05_EpicPRInheritsCodeReview(t *testing.T) {
	want := []string{EpicCodeReviewLabel}

	epic := IssueRef{Number: 1, Labels: []string{"code-review"}}
	member := IssueRef{Number: 2, Labels: []string{" Code-Review "}}
	plain := IssueRef{Number: 3, Labels: []string{"bug"}}

	if got := EpicPRLabels(epic, []IssueRef{member, plain}); !reflect.DeepEqual(got, want) {
		t.Errorf("epic and member: EpicPRLabels = %q, want %q", got, want)
	}
	if got := EpicPRLabels(plain, []IssueRef{plain, member}); !reflect.DeepEqual(got, want) {
		t.Errorf("member only: EpicPRLabels = %q, want %q", got, want)
	}
	if got := EpicPRLabels(epic, nil); !reflect.DeepEqual(got, want) {
		t.Errorf("epic only: EpicPRLabels = %q, want %q", got, want)
	}
	if got := EpicPRLabels(plain, []IssueRef{plain}); len(got) != 0 {
		t.Errorf("none: EpicPRLabels = %q, want no labels", got)
	}
}

// SF-TR-03: the epic PR is refused unless a backup ref holds the head.
func TestSF_TR_03_EpicPRRefusesWithoutBackupRef(t *testing.T) {
	valid := func() EpicPRInput {
		in := epicBodyInput()
		in.Base = "main"
		in.HeadSHA = "0123456789abcdef0123456789abcdef01234567"
		in.BackupSHA = in.HeadSHA
		return in
	}

	refusals := []struct {
		name  string
		field string
		edit  func(*EpicPRInput)
	}{
		{"empty backup", "backup_sha", func(in *EpicPRInput) { in.BackupSHA = "" }},
		{"backup differs", "backup_sha", func(in *EpicPRInput) {
			in.BackupSHA = "fedcba9876543210fedcba9876543210fedcba98"
		}},
		{"empty head", "head_sha", func(in *EpicPRInput) { in.HeadSHA = "" }},
		{"empty base", "base", func(in *EpicPRInput) { in.Base = " " }},
	}
	for _, tc := range refusals {
		in := valid()
		tc.edit(&in)
		_, err := EpicPullRequestSpec(in)
		var inv *InvalidInputError
		if !errors.As(err, &inv) {
			t.Errorf("%s: err = %v, want *InvalidInputError", tc.name, err)
			continue
		}
		if inv.Field != tc.field {
			t.Errorf("%s: Field = %q, want %q", tc.name, inv.Field, tc.field)
		}
	}

	in := valid()
	in.Epic.Labels = []string{"code-review"}
	spec, err := EpicPullRequestSpec(in)
	if err != nil {
		t.Fatalf("EpicPullRequestSpec(valid): %v", err)
	}
	branch, _ := EpicBranch(in.Epic)
	want := PullRequestSpec{
		Title:   "Epic #2362: Epic PRs and trains",
		Body:    RenderEpicPRBody(in),
		HeadRef: branch,
		BaseRef: "main",
		Draft:   true,
		Labels:  []string{EpicCodeReviewLabel},
	}
	if !reflect.DeepEqual(spec, want) {
		t.Fatalf("EpicPullRequestSpec =\n%+v\nwant\n%+v", spec, want)
	}

	in.Labels = []string{EpicReadyLabel}
	spec, err = EpicPullRequestSpec(in)
	if err != nil {
		t.Fatalf("EpicPullRequestSpec(ready): %v", err)
	}
	if spec.Draft {
		t.Fatalf("EpicPullRequestSpec(ready).Draft = true, want false")
	}
}
