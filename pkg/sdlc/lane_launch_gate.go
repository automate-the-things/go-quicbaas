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
	"fmt"
	"strings"
)

// LaneLaunchPolicy configures GateLaneLaunch. Caps are configuration, never
// constants (plan 2360, line 34): LaneLaunchPolicyFor reads it from the
// project's binding.
type LaneLaunchPolicy struct {
	// OpenPRCap is the per-repository cap on open, non-draft pull requests
	// (SF-LN-03, owner ruling F11). It has no default: zero or a negative
	// value is refused and the gate fails closed.
	OpenPRCap int

	// MainFixLabel is the label that admits work onto a red base. Blank
	// means DefaultMainFixLabel.
	MainFixLabel string
}

// LaneLaunchPull is an open pull request of the repository as the launch
// gate reads it (LaneLaunchPullsFrom).
type LaneLaunchPull struct {
	Number  int
	HeadRef string
	Draft   bool

	// Issues are the issues the pull request's body closes.
	Issues []int

	// Continuable is set when a lane may run on this pull request's
	// branch: it lives in the repository itself, one of the factory's
	// identities opened it, and its head is no reserved branch. Every open
	// pull request still counts toward the cap.
	Continuable bool
}

// LaneLaunchSource is what LaneLaunchPullsFrom reads pull requests against.
type LaneLaunchSource struct {
	// Repo is the repository the pull requests are opened on, and RepoURL
	// its web URL (blank when unknown), as ClosingIssueNumbers takes them.
	Repo    RepoRef
	RepoURL string

	// Identities are the forge accounts the factory opens pull requests
	// as. A pull request opened by anyone else is never continued.
	Identities []string

	// ReservedBranches are the branch names a lane never runs on: the
	// default branch and every protected branch.
	ReservedBranches []string
}

// LaneLaunchCandidate is the work a lane would launch for: its issue, the
// epic the issue belongs to (zero when none) and the issue's labels.
type LaneLaunchCandidate struct {
	Issue  int
	Epic   int
	Labels []string
}

// LaneLaunchReason says why GateLaneLaunch refused a launch.
type LaneLaunchReason string

const (
	// LaneLaunchRedBase is a red base branch and work without the
	// main-fix label.
	LaneLaunchRedBase LaneLaunchReason = "red-base"

	// LaneLaunchOpenPRCap is new work while the repository already carries
	// the cap of open, non-draft pull requests.
	LaneLaunchOpenPRCap LaneLaunchReason = "open-pr-cap"
)

// LaneLaunchDecision is GateLaneLaunch's verdict. On an admit, Branch and
// PullRequest name the open pull request the lane continues (both empty
// when the work has none, so the lane starts a branch of its own). On a
// refusal, Reason and Detail say why.
type LaneLaunchDecision struct {
	Admit       bool
	Branch      string
	PullRequest int
	Reason      LaneLaunchReason
	Detail      string
}

// GateLaneLaunch decides whether a lane may launch for candidate c, in this
// order:
//
//  1. a red base admits only work labelled policy.MainFixLabel (SF-LN-03,
//     admitOnBase);
//  2. an open, continuable pull request whose body closes c.Issue or c.Epic
//     makes the lane run on that pull request's branch, the lowest number
//     winning (SF-LN-02); the cap does not apply, as no new pull request
//     follows. A pull request that is not continuable is never a branch
//     the lane runs on;
//  3. otherwise the open-PR cap over non-draft pulls refuses (SF-LN-03),
//     counted by HoldDraftAtOpenPRCap; a cap that is not positive is an
//     *InvalidInputError (F11, no default);
//  4. otherwise the lane is admitted on a branch of its own.
//
// It is pure: it reads only its arguments and modifies none of them.
func GateLaneLaunch(policy LaneLaunchPolicy, base BaseState, pulls []LaneLaunchPull, c LaneLaunchCandidate) (LaneLaunchDecision, error) {
	if policy.OpenPRCap <= 0 {
		// F11: no built-in default; a cap that is not positive fails closed.
		return LaneLaunchDecision{}, &InvalidInputError{
			Field:   "open_pr_cap",
			Message: fmt.Sprintf("lane launch open-PR cap must be positive, got %d", policy.OpenPRCap),
		}
	}
	label := strings.TrimSpace(policy.MainFixLabel)
	if label == "" {
		label = DefaultMainFixLabel
	}

	if !admitOnBase(base, c.Labels, label) {
		return LaneLaunchDecision{
			Reason: LaneLaunchRedBase,
			Detail: fmt.Sprintf("base %s is red at %s; only work labelled %q is launched", base.Branch, base.HeadSHA, label),
		}, nil
	}

	var found *LaneLaunchPull
	for i := range pulls {
		pull := &pulls[i]
		if !pull.Continuable || !laneLaunchPullCloses(*pull, c) {
			continue
		}
		if found == nil || pull.Number < found.Number {
			found = pull
		}
	}
	if found != nil {
		return LaneLaunchDecision{Admit: true, Branch: found.HeadRef, PullRequest: found.Number}, nil
	}

	// SF-LN-03: the gate counts nothing itself; the shared open-PR count
	// (pr_cap.go) decides, so the launch cap and the draft hold agree.
	prs := make([]ForgePullRequest, 0, len(pulls))
	for _, pull := range pulls {
		prs = append(prs, ForgePullRequest{Number: pull.Number, State: "open", HeadRef: pull.HeadRef, Draft: pull.Draft})
	}
	atCap, err := HoldDraftAtOpenPRCap(OpenPRCapPolicy{Cap: policy.OpenPRCap}, prs, 0)
	if err != nil {
		return LaneLaunchDecision{}, err
	}
	if atCap {
		return LaneLaunchDecision{
			Reason: LaneLaunchOpenPRCap,
			Detail: fmt.Sprintf("%d open non-draft pull requests reach the cap of %d", CountOpenNonDraftPRs(prs), policy.OpenPRCap),
		}, nil
	}
	return LaneLaunchDecision{Admit: true}, nil
}

// laneLaunchPullCloses reports whether pull closes the candidate's issue or
// its epic. A zero issue or epic matches nothing.
func laneLaunchPullCloses(pull LaneLaunchPull, c LaneLaunchCandidate) bool {
	for _, n := range pull.Issues {
		if n <= 0 {
			continue
		}
		if n == c.Issue || n == c.Epic {
			return true
		}
	}
	return false
}

// LaneLaunchPullsFrom reads the forge's open pull requests as the launch gate
// sees them: number, head branch, draft state, the issues each body closes
// (ClosingIssueNumbers over the body only) and whether a lane may continue
// it. A pull request is continuable only when its head repository is
// src.Repo (a fork's or an unknown head is not), its author is one of
// src.Identities (compared case-insensitively) and its head branch is
// neither blank nor one of src.ReservedBranches. A merged pull request, or
// one whose State is not open (compared case-insensitively), is dropped. A
// nil slice gives nil.
func LaneLaunchPullsFrom(prs []ForgePullRequest, src LaneLaunchSource) []LaneLaunchPull {
	if prs == nil {
		return nil
	}
	identities := map[string]bool{}
	for _, id := range src.Identities {
		if id = strings.ToLower(strings.TrimSpace(id)); id != "" {
			identities[id] = true
		}
	}
	reserved := map[string]bool{}
	for _, branch := range src.ReservedBranches {
		if branch = strings.TrimSpace(branch); branch != "" {
			reserved[branch] = true
		}
	}
	pulls := make([]LaneLaunchPull, 0, len(prs))
	for _, pr := range prs {
		if pr.Merged || !strings.EqualFold(strings.TrimSpace(pr.State), "open") {
			continue
		}
		head := strings.TrimSpace(pr.HeadRef)
		continuable := sameRepo(pr.HeadRepo, src.Repo) &&
			identities[strings.ToLower(strings.TrimSpace(pr.Author))] &&
			head != "" && head == pr.HeadRef && !reserved[head]
		pulls = append(pulls, LaneLaunchPull{
			Number:      pr.Number,
			HeadRef:     pr.HeadRef,
			Draft:       pr.Draft,
			Issues:      ClosingIssueNumbers(src.Repo, src.RepoURL, pr.Body),
			Continuable: continuable,
		})
	}
	return pulls
}

// LaneLaunchPolicyFor is the launch policy of a bound project (SF-LN-03):
// the cap is the binding's per-repository OpenPRCap (F11, no default; the
// gate refuses one that is not positive), and the main-fix label is
// DefaultMainFixLabel, as the issue source uses, since the binding names no
// label of its own.
func LaneLaunchPolicyFor(binding *ProjectBinding) (LaneLaunchPolicy, error) {
	if binding == nil {
		return LaneLaunchPolicy{}, &InvalidInputError{Field: "binding", Message: "must not be nil"}
	}
	return LaneLaunchPolicy{OpenPRCap: binding.OpenPRCap, MainFixLabel: DefaultMainFixLabel}, nil
}
