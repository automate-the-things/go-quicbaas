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

// Launch gates (SF-LN-02, SF-LN-03): the checks the factory makes before
// every lane launch. Each gate reuses a rule the package already has: the
// epic PR match (EpicBranch, isEpicPull), the base branch's health
// (BaseState, admitOnBase) and the open-PR cap (HoldDraftAtOpenPRCap). None
// counts or classifies anything of its own.

// laneLaunchBranch is the branch a lane for a row launches on (SF-LN-02).
// When the row belongs to an epic (epic non-nil) and the epic has an open
// pull request from its epic branch in repo itself, the lane runs on that
// pull request's head branch, so the row's work lands in the epic PR. Every
// other case, including no epic, an epic with no open PR, a merged or
// closed epic PR, or a fork's PR whose head carries the same branch name,
// launches on rowBranch. An epic whose branch cannot be named (EpicBranch
// refuses it) is refused with that *InvalidInputError.
func laneLaunchBranch(repo RepoRef, epic *IssueRef, rowBranch string, pulls []ForgePullRequest) (string, error) {
	if epic == nil {
		return rowBranch, nil
	}
	head, err := EpicBranch(*epic)
	if err != nil {
		return "", err
	}
	for _, pr := range pulls {
		if isEpicPull(repo, head, pr) {
			return pr.HeadRef, nil
		}
	}
	return rowBranch, nil
}
