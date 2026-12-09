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

// DefaultLaneLaunchOpenPRCap is the number of open, non-draft pull requests a
// repository may carry before the factory launches no lane for new work
// (SF-LN-03). The cap is per repository.
const DefaultLaneLaunchOpenPRCap = 3

// LaneLaunchPolicy configures GateLaneLaunch.
type LaneLaunchPolicy struct {
	// OpenPRCap is the per-repository cap on open, non-draft pull requests.
	// Zero means DefaultLaneLaunchOpenPRCap; a negative value is an error.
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
//  3. otherwise the open-PR cap over non-draft pulls refuses (SF-LN-03);
//  4. otherwise the lane is admitted on a branch of its own.
//
// It is pure: it reads only its arguments and modifies none of them.
func GateLaneLaunch(policy LaneLaunchPolicy, base BaseState, pulls []LaneLaunchPull, c LaneLaunchCandidate) (LaneLaunchDecision, error) {
	if policy.OpenPRCap < 0 {
		return LaneLaunchDecision{}, fmt.Errorf("sdlc: lane launch open-PR cap %d is negative", policy.OpenPRCap)
	}
	limit := policy.OpenPRCap
	if limit == 0 {
		limit = DefaultLaneLaunchOpenPRCap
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

	open := 0
	for _, pull := range pulls {
		if !pull.Draft {
			open++
		}
	}
	if open >= limit {
		return LaneLaunchDecision{
			Reason: LaneLaunchOpenPRCap,
			Detail: fmt.Sprintf("%d open non-draft pull requests reach the cap of %d", open, limit),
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
// closes (ClosingIssueNumbers over the body only). A nil slice gives nil.
func LaneLaunchPullsFrom(prs []ForgePullRequest, repo RepoRef, repoURL string) []LaneLaunchPull {
	if prs == nil {
		return nil
	}
	pulls := make([]LaneLaunchPull, 0, len(prs))
	for _, pr := range prs {
		pulls = append(pulls, LaneLaunchPull{
			Number:  pr.Number,
			HeadRef: pr.HeadRef,
			Draft:   pr.Draft,
			Issues:  ClosingIssueNumbers(repo, repoURL, pr.Body),
		})
	}
	return pulls
}
