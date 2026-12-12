// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	"strconv"
	"strings"
)

// epicFoldMarker marks the pointer comment a fold posts on the member pull
// request it closes. With " epic=<n>" it names the epic the member was
// folded into, so a second call recognises its own work.
const epicFoldMarker = "quicbaas-sdlc:epic-fold"

// epicFoldGit is the git a fold needs: the signed no-fast-forward merge of a
// member's head into the checked-out epic branch, and the plain push of the
// epic branch.
type epicFoldGit interface {
	merge(head branchMergeHead) (string, *mergeRefusal, error)
	push(branch string) (string, error)
}

// containerEpicFolder folds on a container whose work directory has the epic
// branch checked out, through the branch merge and the one publication path.
type containerEpicFolder struct {
	merger *branchMerger
}

// merge is the signed --no-ff branch merge (SF-TR-03): never a squash,
// rebase, cherry-pick or fast-forward.
func (c *containerEpicFolder) merge(head branchMergeHead) (string, *mergeRefusal, error) {
	return c.merger.merge(head)
}

// push publishes the epic branch over its own remote head, so only the
// fold's new commits are verified, and never forces.
func (c *containerEpicFolder) push(branch string) (string, error) {
	return c.merger.publisher.Push(publishPlan{WorkDir: c.merger.workDir, Branch: branch, Base: branch})
}

// FoldMemberInput names the epic pull request and the stray member pull
// request to fold into it.
type FoldMemberInput struct {
	Epic   int
	Member int
}

// FoldMemberResult is what a fold did. Folded is set when the member was
// merged into the epic branch and closed; AlreadyFolded when an earlier call
// had done it. A refusal is FoldRefusal (a merge refusal reason) with its
// Detail; WakeFixLane asks the caller for a fix lane (SF-TR-04), and is set
// only for a conflict.
type FoldMemberResult struct {
	Folded        bool
	AlreadyFolded bool
	WakeFixLane   bool
	EpicHead      string
	FoldRefusal   string
	Detail        string
}

// FoldMemberPR folds a member pull request found beside its epic pull
// request into the epic (#2362 plan Q3, the owner's answer (b)): the
// member's branch is merged into the epic branch at the member's head by the
// signed no-fast-forward branch merge (SF-TR-03), the epic branch is pushed,
// one pointer comment to the epic is posted on the member, and the member is
// closed without being merged. It never squashes, rebases, cherry-picks or
// fast-forwards, and never merges a pull request through the forge.
//
// A refusal (a conflict, a moved head, an unsigned or attributed commit) is
// a result, not an error, and like an error it pushes, comments and closes
// nothing; a conflict sets WakeFixLane (SF-TR-04). A second call after a fold
// finds the closed member carrying the pointer and does nothing. A call
// retried after a crash between the push and the close merges nothing new
// (the head is already in the epic branch), posts the pointer only when it
// is missing and closes the member.
func FoldMemberPR(ctx context.Context, forge ForgeBackend, repo RepoRef, git epicFoldGit, in FoldMemberInput) (*FoldMemberResult, error) {
	switch {
	case forge == nil:
		return nil, &InvalidInputError{Field: "forge", Message: "a fold needs a forge"}
	case git == nil:
		return nil, &InvalidInputError{Field: "git", Message: "a fold needs the epic branch's git"}
	case strings.TrimSpace(repo.Owner) == "" || strings.TrimSpace(repo.Repo) == "":
		return nil, &InvalidInputError{Field: "repo", Message: "owner and repository are required"}
	case in.Epic <= 0:
		return nil, &InvalidInputError{Field: "epic", Message: "must be a pull request number"}
	case in.Member <= 0:
		return nil, &InvalidInputError{Field: "member", Message: "must be a pull request number"}
	case in.Epic == in.Member:
		return nil, &InvalidInputError{Field: "member", Message: "an epic pull request is not its own member"}
	}
	epic, err := forge.GetPullRequest(ctx, repo, in.Epic)
	if err != nil {
		return nil, err
	}
	if epic == nil || pullRequestStateFor(epic) != PullRequestOpen {
		return nil, &InvalidInputError{Field: "epic", Message: "the epic pull request is not open"}
	}
	if !foldSameRepo(repo, epic) || strings.TrimSpace(epic.HeadRef) == "" {
		return nil, &InvalidInputError{Field: "epic", Message: "the epic pull request's branch is not in this repository"}
	}
	member, err := forge.GetPullRequest(ctx, repo, in.Member)
	if err != nil {
		return nil, err
	}
	if member == nil || !foldSameRepo(repo, member) || strings.TrimSpace(member.HeadRef) == "" ||
		strings.TrimSpace(member.HeadSHA) == "" {
		return nil, &InvalidInputError{Field: "member", Message: "the member pull request's branch is not in this repository"}
	}
	if member.HeadRef == epic.HeadRef {
		return nil, &InvalidInputError{Field: "member", Message: "the member pull request is on the epic branch"}
	}
	marker := epicFoldMarker + " epic=" + strconv.Itoa(in.Epic)
	if pullRequestStateFor(member) != PullRequestOpen {
		posted, err := foldPointerPosted(ctx, forge, repo, in.Member, marker)
		if err != nil {
			return nil, err
		}
		if !posted {
			return nil, &InvalidInputError{Field: "member", Message: "the member pull request is closed and was not folded into this epic"}
		}
		return &FoldMemberResult{AlreadyFolded: true}, nil
	}
	_, refusal, err := git.merge(branchMergeHead{
		Branch:  member.HeadRef,
		HeadSHA: member.HeadSHA,
		Message: "Merge #" + strconv.Itoa(in.Member) + ": " + strings.TrimSpace(member.Title),
	})
	if err != nil {
		return nil, err
	}
	if refusal != nil {
		return &FoldMemberResult{
			FoldRefusal: string(refusal.Reason),
			Detail:      refusal.Detail,
			WakeFixLane: refusal.Reason == mergeRefusedConflict,
		}, nil
	}
	head, err := git.push(epic.HeadRef)
	if err != nil {
		return nil, err
	}
	posted, err := foldPointerPosted(ctx, forge, repo, in.Member, marker)
	if err != nil {
		return nil, err
	}
	if !posted {
		if _, err := forge.CommentOnPullRequest(ctx, repo, in.Member, epicFoldComment(in.Epic, epic.HeadRef, head)); err != nil {
			return nil, err
		}
	}
	if err := forge.ClosePullRequest(ctx, repo, in.Member); err != nil {
		return nil, err
	}
	return &FoldMemberResult{Folded: true, EpicHead: head}, nil
}

// foldSameRepo reports whether a pull request's head is in repo; a zero
// head repository is never ours.
func foldSameRepo(repo RepoRef, pr *ForgePullRequest) bool {
	return pr.HeadRepo.Owner != "" && pr.HeadRepo.Repo != "" &&
		strings.EqualFold(pr.HeadRepo.Owner, repo.Owner) &&
		strings.EqualFold(pr.HeadRepo.Repo, repo.Repo)
}

// foldPointerPosted reports whether a comment on the pull request carries
// the fold marker.
func foldPointerPosted(ctx context.Context, forge ForgeBackend, repo RepoRef, number int, marker string) (bool, error) {
	comments, err := forge.ListPullRequestComments(ctx, repo, number)
	if err != nil {
		return false, err
	}
	for _, comment := range comments {
		if strings.Contains(comment.Body, marker) {
			return true, nil
		}
	}
	return false, nil
}

// epicFoldComment is the pointer posted on a folded member pull request.
func epicFoldComment(epic int, branch, head string) string {
	return "Folded into #" + strconv.Itoa(epic) + " by a signed no-fast-forward merge into `" + branch +
		"` (now at " + shortSHA(head) + "). This pull request is closed rather than merged because its " +
		"change now rides in the epic pull request.\n" +
		"<!-- " + epicFoldMarker + " epic=" + strconv.Itoa(epic) + " -->\n"
}
