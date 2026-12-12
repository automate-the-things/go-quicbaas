package sdlc

import (
	"context"
	"errors"
	"fmt"
)

// CommitTreeReader reads the tree a commit records. It is the one question
// the stranded-work detector asks of a repository.
type CommitTreeReader interface {
	// CommitTree returns the SHA of the tree commit sha records.
	CommitTree(ctx context.Context, repo RepoRef, sha string) (string, error)
}

// BranchDeleter deletes a branch on the forge.
type BranchDeleter interface {
	DeleteBranch(ctx context.Context, repo RepoRef, branch string) error
}

// StrandedVerdict is the stranded-work detector's answer for one merged
// branch. Landed is true only when the merge commit records exactly the
// tree of the branch tip, so deleting the branch loses nothing. Anything
// else, including a tree that could not be read, is stranded work and
// Reason says why.
type StrandedVerdict struct {
	Landed     bool
	Reason     string
	BranchTree string
	MergeTree  string
}

// ErrBranchNotLanded is the deletion guard's refusal: the verdict does not
// say the branch's work landed, so the branch is kept.
var ErrBranchNotLanded = errors.New("branch work has not landed")

// DetectStranded compares the tree of the merge commit with the tree of the
// branch tip. Equal trees mean every change on the branch is on the target;
// a branch tip with work the merge does not carry (a commit pushed after
// the head the merge pinned, say) records a different tree. It fails
// closed: an empty SHA or a tree it cannot read is never landed. The error
// is returned only for a cancelled context.
func DetectStranded(ctx context.Context, trees CommitTreeReader, repo RepoRef, branchTipSHA, mergeSHA string) (StrandedVerdict, error) {
	switch {
	case trees == nil:
		return StrandedVerdict{Reason: "no tree reader, so the branch cannot be compared with the merge"}, nil
	case branchTipSHA == "":
		return StrandedVerdict{Reason: "the branch tip is not known"}, nil
	case mergeSHA == "":
		return StrandedVerdict{Reason: "the merge commit is not known"}, nil
	}
	var v StrandedVerdict
	branchTree, err := trees.CommitTree(ctx, repo, branchTipSHA)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return StrandedVerdict{}, ctxErr
		}
		v.Reason = fmt.Sprintf("the tree of branch tip %s could not be read: %v", branchTipSHA, err)
		return v, nil
	}
	v.BranchTree = branchTree
	mergeTree, err := trees.CommitTree(ctx, repo, mergeSHA)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return StrandedVerdict{}, ctxErr
		}
		v.Reason = fmt.Sprintf("the tree of merge commit %s could not be read: %v", mergeSHA, err)
		return v, nil
	}
	v.MergeTree = mergeTree
	switch {
	case branchTree == "" || mergeTree == "":
		v.Reason = "an empty tree was read, so the branch cannot be compared with the merge"
	case branchTree != mergeTree:
		v.Reason = fmt.Sprintf("branch tip %s records tree %s, merge commit %s records tree %s: the branch carries work the merge does not",
			branchTipSHA, branchTree, mergeSHA, mergeTree)
	default:
		v.Landed = true
		v.Reason = "the merge commit records the branch tip's tree"
	}
	return v, nil
}

// DeleteLandedBranch deletes branch only when the verdict says its work
// landed. Any other verdict keeps the branch and returns ErrBranchNotLanded
// with the verdict's reason; DeleteBranch is not called.
func DeleteLandedBranch(ctx context.Context, deleter BranchDeleter, repo RepoRef, branch string, v StrandedVerdict) error {
	if !v.Landed {
		return fmt.Errorf("keep branch %s: %w: %s", branch, ErrBranchNotLanded, v.Reason)
	}
	if deleter == nil {
		return fmt.Errorf("delete branch %s: no branch deleter", branch)
	}
	if branch == "" {
		return errors.New("delete branch: no branch named")
	}
	if err := deleter.DeleteBranch(ctx, repo, branch); err != nil {
		return fmt.Errorf("delete branch %s: %w", branch, err)
	}
	return nil
}
