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
	"net/url"
	"regexp"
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
	// Profile is the binding's profile. Only ProfileAINative asks an epic for
	// a plan, so only its body has a plan section.
	Profile SDLCProfile
	// Forge is the kind of forge the PR is opened on, which decides the shape
	// of a link to a file. EpicPR sets it from the forge it is given.
	Forge ForgeType
	// RepoURL is the repository's web address as the forge reports it, the
	// part of an issue's URL before "/issues/<n>". The plan's link needs it.
	RepoURL string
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
// the epic and its members, sorted ascending and deduplicated; under the
// ai-native profile, the epic's plan; the docs files changed (paths under docs/ or ending .md), sorted and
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

	if in.Profile == ProfileAINative {
		b.WriteString("\n## Plan\n\n" + epicPlanLink(in) + "\n")
	}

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

// epicPlanLink links the epic's plan at the head commit. The path stands alone
// when the input makes no link; EpicPullRequestSpec refuses such an input.
func epicPlanLink(in EpicPRInput) string {
	if in.Epic.Number <= 0 {
		return "None."
	}
	path := PlanPath(in.Epic.Number)
	address, err := epicPlanURL(in)
	if err != nil {
		return path
	}
	return "[" + path + "](" + address + ")"
}

// epicHeadCommit is a full git object name, SHA-1 or SHA-256.
var epicHeadCommit = regexp.MustCompile(`^(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})$`)

// epicPlanURL is the absolute address of the epic's plan at the head commit,
// as the forge serves a file. It refuses a head that is no commit and a
// repository address that is no plain web address, since both go into a
// Markdown link target.
func epicPlanURL(in EpicPRInput) (string, error) {
	head := strings.TrimSpace(in.HeadSHA)
	if !epicHeadCommit.MatchString(head) {
		return "", &InvalidInputError{Field: "head_sha", Message: "the head of an epic pull request must be a full commit ID"}
	}
	repo := strings.TrimRight(strings.TrimSpace(in.RepoURL), "/")
	parsed, err := url.Parse(repo)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil ||
		strings.ContainsAny(repo, "()<>[]\\\"?# \t\r\n") {
		return "", &InvalidInputError{Field: "repo_url", Message: "the plan's link needs the repository's plain web address"}
	}
	var blob string
	switch in.Forge {
	case ForgeGitHub:
		blob = repo + "/blob/"
	case ForgeGitea:
		blob = repo + "/src/commit/"
	case ForgeGitLab:
		// An issue's own URL on GitLab carries the "/-" separator already.
		blob = strings.TrimSuffix(repo, "/-") + "/-/blob/"
	default:
		return "", &InvalidInputError{Field: "forge", Message: "the plan's link needs a forge whose file addresses are known"}
	}
	return blob + head + "/" + PlanPath(in.Epic.Number), nil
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
// head (BackupSHA equals HeadSHA, a full commit ID) and a base is named, and,
// under the ai-native profile, unless the plan can be linked. The head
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
	if !epicHeadCommit.MatchString(head) {
		return PullRequestSpec{}, &InvalidInputError{
			Field:   "head_sha",
			Message: "the head of an epic pull request must be a full commit ID",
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
	if in.Profile == ProfileAINative {
		if _, err := epicPlanURL(in); err != nil {
			return PullRequestSpec{}, err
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
