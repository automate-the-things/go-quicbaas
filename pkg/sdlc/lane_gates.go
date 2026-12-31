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
	"fmt"
	"strings"
)

// Launch gates (SF-LN-02, SF-LN-03): the checks the factory makes before
// every lane launch. Each gate reuses a rule the package already has: the
// epic's issue number in a head branch (issueBranchNumber), the base
// branch's health (BaseState, admitOnBase) and the open-PR cap
// (HoldDraftAtOpenPRCap). They run in Hooks.Prepare, the lane launch. None
// counts or classifies anything of its own. The
// epic's pull request is found by the epic's issue number, never its title,
// so a renamed epic keeps its pull request.

// laneLaunchBranch is the branch a lane for a row launches on (SF-LN-02).
// When the row belongs to an epic (epic non-nil) and the epic has an open
// pull request in repo itself whose head branch is issue/<n> or
// issue/<n>-<slug> for the epic's issue number n, the lane runs on that pull
// request's head branch, so the row's work lands in the epic PR. The pull
// request is found by the epic's issue number, never its title, so a renamed
// epic keeps its PR. Every other case, including no epic, an epic with no
// open PR, a merged or closed epic PR, or a fork's PR whose head carries the
// same branch name, launches on rowBranch. An epic whose branch cannot be
// named (EpicBranch refuses it) is refused with that *InvalidInputError, and
// so are two or more open pull requests from the epic's branches.
// ErrLaneRefused is the sentinel every *LaneRefusedError matches: the lane
// launch gate refused the lane, so it did not launch.
var ErrLaneRefused = errors.New("sdlc: the lane launch gate refused the lane")

// LaneRefusedError is the lane launch gate's refusal of the lane for Issue;
// Reason says why (for example a red base and no main-fix label).
type LaneRefusedError struct {
	Issue  int
	Reason string
}

func (e *LaneRefusedError) Error() string {
	return fmt.Sprintf("sdlc: lane for issue #%d refused: %s", e.Issue, e.Reason)
}

// Is makes errors.Is(err, ErrLaneRefused) true for every refusal.
func (e *LaneRefusedError) Is(target error) bool { return target == ErrLaneRefused }

func laneLaunchBranch(repo RepoRef, epic *IssueRef, rowBranch string, pulls []ForgePullRequest) (string, error) {
	if epic == nil {
		return rowBranch, nil
	}
	if _, err := EpicBranch(*epic); err != nil {
		return "", err
	}
	var found []string
	for _, pr := range pulls {
		if !strings.EqualFold(pr.State, "open") || pr.Merged {
			continue
		}
		if !strings.EqualFold(pr.HeadRepo.Owner, repo.Owner) || !strings.EqualFold(pr.HeadRepo.Repo, repo.Repo) {
			continue
		}
		if n, ok := issueBranchNumber(pr.HeadRef); ok && n == epic.Number {
			found = append(found, pr.HeadRef)
		}
	}
	switch len(found) {
	case 0:
		return rowBranch, nil
	case 1:
		return found[0], nil
	default:
		return "", &InvalidInputError{
			Field:   "head_ref",
			Message: fmt.Sprintf("%d open pull requests come from the branch of epic #%d; an epic has one", len(found), epic.Number),
		}
	}
}

// laneGateDecision is the launch gate's answer for one lane (SF-LN-02,
// SF-LN-03). A refused lane does not launch and reason says why. An
// admitted lane with holdDraft set launches, but its pull request must stay
// draft: the repository is at its open-PR cap, so verified work waits in
// its branch until an open pull request merges or closes.
type laneGateDecision struct {
	admit     bool
	holdDraft bool
	reason    string
}

// laneLaunchGate decides one lane launch from the base branch's health and
// the repository's open-PR cap. The cap is validated first: a cap of zero or
// less refuses the lane and returns the *InvalidInputError the policy gives
// (fail closed). While base is red (BaseState.Red: a pending or unchecked
// base is not red) only a lane whose labels carry DefaultMainFixLabel is
// admitted (admitOnBase). An admitted lane holds its PR as draft when
// HoldDraftAtOpenPRCap says the repository is at its cap; drafts are not
// counted against it.
func laneLaunchGate(base BaseState, labels []string, policy OpenPRCapPolicy, pulls []ForgePullRequest) (laneGateDecision, error) {
	hold, err := HoldDraftAtOpenPRCap(policy, pulls, 0)
	if err != nil {
		return laneGateDecision{holdDraft: true, reason: err.Error()}, err
	}
	if !admitOnBase(base, labels, DefaultMainFixLabel) {
		return laneGateDecision{
			reason: "base branch " + base.Branch + " is red: only a lane labelled " + DefaultMainFixLabel + " is admitted",
		}, nil
	}
	if hold {
		return laneGateDecision{
			admit:     true,
			holdDraft: true,
			reason:    "repository is at its open-PR cap: the pull request stays draft and verified work waits in its branch",
		}, nil
	}
	return laneGateDecision{admit: true}, nil
}
