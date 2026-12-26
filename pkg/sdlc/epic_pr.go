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
	"sort"
	"strconv"
	"strings"
)

// Epic pull request labels (SF-TR-05).
const (
	// EpicReadyLabel marks an epic PR ready for review; until it is set the
	// PR stays draft.
	EpicReadyLabel = "task:ready"
	// EpicCodeReviewLabel is inherited by the epic PR from the epic or any
	// member issue that carries it.
	EpicCodeReviewLabel = "code-review"
)

// EpicPRInput is everything the epic pull request spec is built from. The
// builder is pure: the caller gathers the head, the backup ref and the
// changed paths from git and the forge.
type EpicPRInput struct {
	// Epic is the epic issue; it names the branch and the title.
	Epic IssueRef
	// Members are the member issues the epic PR closes with the epic.
	Members []IssueRef
	// Base is the branch the PR merges into.
	Base string
	// HeadSHA is the commit the epic branch points at.
	HeadSHA string
	// BackupSHA is the commit the backup ref points at (SF-TR-03).
	BackupSHA string
	// ChangedPaths are the paths the epic branch changes against Base.
	ChangedPaths []string
	// OpenQuestions are the plan's questions still open.
	OpenQuestions []string
	// Labels are the labels the epic PR carries now.
	Labels []string
}

// EpicBranch names the branch an epic lands from: issue/<n>-<slug>, the same
// name a GitHub-flow issue branch gets, and never a train branch (SF-TR-01).
func EpicBranch(epic IssueRef) (string, error) {
	return issueBranch("issue/", epic)
}

// RenderEpicPRBody renders the epic PR body (SF-TR-05): the Closes lines for
// the epic and its members, sorted ascending and deduplicated; the epic's
// plan; the docs files changed (paths under docs/ or ending .md), sorted and
// deduplicated; and the open questions, numbered. An empty section reads
// "None.". The input is not modified, and the same input renders
// byte-identical.
func RenderEpicPRBody(in EpicPRInput) string {
	var b strings.Builder

	b.WriteString("## Closes\n\n")
	closes := epicCloses(in.Epic, in.Members)
	if len(closes) == 0 {
		b.WriteString("None.\n")
	}
	for _, n := range closes {
		b.WriteString("Closes #" + strconv.Itoa(n) + "\n")
	}

	b.WriteString("\n## Plan\n\n" + epicPlanLink(in.Epic.Number, in.HeadSHA) + "\n")

	b.WriteString("\n## Docs changed\n\n")
	docs := epicDocsChanged(in.ChangedPaths)
	if len(docs) == 0 {
		b.WriteString("None.\n")
	}
	for _, p := range docs {
		b.WriteString("- " + p + "\n")
	}

	b.WriteString("\n## Open questions\n\n")
	n := 0
	for _, q := range in.OpenQuestions {
		q = strings.TrimSpace(q)
		if q == "" {
			continue
		}
		n++
		b.WriteString(strconv.Itoa(n) + ". " + q + "\n")
	}
	if n == 0 {
		b.WriteString("None.\n")
	}
	return b.String()
}

// epicPlanLink links the epic's plan at the head commit. A forge resolves a
// relative link in a pull request against the pull request's own address, so
// the link climbs to the repository and names the blob, as GitHub serves it.
// Without a head there is nothing to link, and the path stands alone.
func epicPlanLink(epic int, head string) string {
	if epic <= 0 {
		return "None."
	}
	path := PlanPath(epic)
	if head == "" {
		return path
	}
	return "[" + path + "](../blob/" + head + "/" + path + ")"
}

// epicCloses returns the positive issue numbers of the epic and its members,
// sorted ascending and deduplicated (SF-TR-05).
func epicCloses(epic IssueRef, members []IssueRef) []int {
	seen := make(map[int]bool, len(members)+1)
	out := make([]int, 0, len(members)+1)
	add := func(n int) {
		if n <= 0 || seen[n] {
			return
		}
		seen[n] = true
		out = append(out, n)
	}
	add(epic.Number)
	for _, m := range members {
		add(m.Number)
	}
	sort.Ints(out)
	return out
}

// epicDocsChanged returns the changed paths that are docs (under docs/ or
// ending .md), sorted and deduplicated (SF-TR-05).
func epicDocsChanged(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		if !strings.HasPrefix(p, "docs/") && !strings.HasSuffix(p, ".md") {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// EpicPRIsDraft reports whether the epic PR stays draft: it does until it is
// labelled task:ready (SF-TR-05). The match is case-insensitive and ignores
// surrounding space.
func EpicPRIsDraft(labels []string) bool {
	return !IssueRef{Labels: labels}.HasLabel(EpicReadyLabel)
}

// EpicPRLabels returns the labels the epic PR inherits (SF-TR-05): exactly
// one code-review label when the epic or any member carries it, else none.
func EpicPRLabels(epic IssueRef, members []IssueRef) []string {
	if epic.HasLabel(EpicCodeReviewLabel) {
		return []string{EpicCodeReviewLabel}
	}
	for _, m := range members {
		if m.HasLabel(EpicCodeReviewLabel) {
			return []string{EpicCodeReviewLabel}
		}
	}
	return nil
}

// EpicPullRequestSpec builds the epic pull request (SF-TR-01, SF-TR-03,
// SF-TR-05). It refuses with *InvalidInputError unless a backup ref holds the
// head (BackupSHA equals a non-empty HeadSHA) and a base is named. The head
// is EpicBranch, the body RenderEpicPRBody, and the PR is draft until it is
// labelled task:ready.
func EpicPullRequestSpec(in EpicPRInput) (PullRequestSpec, error) {
	branch, err := EpicBranch(in.Epic)
	if err != nil {
		return PullRequestSpec{}, err
	}
	base := strings.TrimSpace(in.Base)
	if base == "" {
		return PullRequestSpec{}, &InvalidInputError{
			Field:   "base",
			Message: "an epic pull request needs a base branch",
		}
	}
	head := strings.TrimSpace(in.HeadSHA)
	if head == "" {
		return PullRequestSpec{}, &InvalidInputError{
			Field:   "head_sha",
			Message: "an epic pull request needs the head commit of its branch",
		}
	}
	backup := strings.TrimSpace(in.BackupSHA)
	if backup == "" {
		return PullRequestSpec{}, &InvalidInputError{
			Field:   "backup_sha",
			Message: "an epic pull request is refused without a backup ref",
		}
	}
	if !strings.EqualFold(backup, head) {
		return PullRequestSpec{}, &InvalidInputError{
			Field:   "backup_sha",
			Message: "the backup ref does not hold the epic branch head",
		}
	}
	return PullRequestSpec{
		Title:   "Epic #" + strconv.Itoa(in.Epic.Number) + ": " + strings.TrimSpace(in.Epic.Title),
		Body:    RenderEpicPRBody(in),
		HeadRef: branch,
		BaseRef: base,
		Draft:   EpicPRIsDraft(in.Labels),
		Labels:  EpicPRLabels(in.Epic, in.Members),
	}, nil
}
