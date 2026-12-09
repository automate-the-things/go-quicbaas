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
//  2. an open pull request whose body closes c.Issue or c.Epic makes the
//     lane run on that pull request's branch, the lowest number winning
//     (SF-LN-02); the cap does not apply, as no new pull request follows;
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
		if !laneLaunchPullCloses(*pull, c) {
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
// sees them: number, head branch, draft state and the issues each body
// closes (ClosingIssueNumbers over the body only). A merged pull request, or
// one whose State is not open (compared case-insensitively), is dropped. A
// nil slice gives nil.
func LaneLaunchPullsFrom(prs []ForgePullRequest, repo RepoRef, repoURL string) []LaneLaunchPull {
	if prs == nil {
		return nil
	}
	pulls := make([]LaneLaunchPull, 0, len(prs))
	for _, pr := range prs {
		if pr.Merged || !strings.EqualFold(strings.TrimSpace(pr.State), "open") {
			continue
		}
		pulls = append(pulls, LaneLaunchPull{
			Number:  pr.Number,
			HeadRef: pr.HeadRef,
			Draft:   pr.Draft,
			Issues:  ClosingIssueNumbers(repo, repoURL, pr.Body),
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
