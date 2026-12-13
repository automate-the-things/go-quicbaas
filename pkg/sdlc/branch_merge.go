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
	"errors"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// Merging a branch into a branch — git, in a job's container
// =============================================================================
//
// THE DAEMON RUNS NO GIT, here as everywhere. Every command below is an
// argument vector executed in the job's own container, in the checkout the
// shared seam made there (checkout.go), signing against the project's agent
// exactly as a worker's commit does (publish.go). It is how a member pull
// request's branch is folded into its epic branch (SF-TR-03): start from the
// epic branch, merge the member's approved head on top, and push.
//
// A MERGE, NEVER A REBASE OR A SQUASH (SF-TR-07). The merged head stays an
// ancestor of the result, so every lane's signed commits survive unchanged
// and nothing was rewritten to get there.

// mergeRefusalReason names why a branch was not merged.
type mergeRefusalReason string

const (
	// mergeRefusedHeadMoved: the branch no longer carries the approved head.
	mergeRefusedHeadMoved mergeRefusalReason = "head_moved"

	// mergeRefusedConflict: the branch does not merge cleanly; the merge was
	// aborted and a fix lane resolves it (SF-TR-04).
	mergeRefusedConflict mergeRefusalReason = "conflict"

	// mergeRefusedUnsigned: a commit to be merged is not signed by a key the
	// project trusts for it.
	mergeRefusedUnsigned mergeRefusalReason = "unsigned"

	// mergeRefusedAttribution: a commit to be merged carries an AI
	// attribution trailer.
	mergeRefusedAttribution mergeRefusalReason = "attribution"
)

// mergeRefusal is a merge that was refused, with the reason a person reads.
type mergeRefusal struct {
	Reason mergeRefusalReason
	Detail string
}

// mergeSource is the branch to merge, at the head that was approved, and the
// pull request it came from, which names the merge commit.
type mergeSource struct {
	PullRequest int
	Title       string
	Branch      string
	HeadSHA     string
}

// branchMerger merges branches into the branch checked out in a job's
// container.
type branchMerger struct {
	gitSteps

	// publisher pushes the result through the one path every publication
	// takes, which verifies every outgoing commit's signature first.
	publisher *publisher

	// project supplies the commit identity and the repository URL.
	project *orchestration.Project

	// signing is the agent the merge commits are signed against.
	signing *SigningSession

	// workDir is the checkout inside the container.
	workDir string

	// target is the branch merged into.
	target string
}

// Base answers the commit the checkout started from: the target's tip.
func (b *branchMerger) Base() (string, error) {
	result, err := b.run(b.workDir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.Stdout), nil
}

// Merge merges one approved head into the target. It answers the target's new
// head, or a refusal when the branch no longer carries the approved head, a
// commit it brings is unsigned or attributed, or it does not merge cleanly.
//
// THE FETCH IS BY BRANCH AND THE HEAD IS CHECKED AFTER. A forge serves a
// branch; whether it serves an arbitrary commit depends on server settings the
// module does not control. So the branch is fetched and what arrived is
// compared with the approved head: a branch that moved on is a change whose
// approval no longer covers what would be merged, and it is refused.
//
// A CONFLICT IS ABORTED, NEVER RESOLVED. Resolving it would put a line in the
// target that no reviewer approved; the merge is refused with the conflicted
// files named, and a fix lane resolves it (SF-TR-04).
func (b *branchMerger) Merge(src mergeSource) (string, *mergeRefusal, error) {
	if err := b.publisher.refreshCredential(); err != nil {
		return "", nil, err
	}
	fetch := credentialHelperArgs(b.project.Git.RepoURL)
	fetch = append(fetch, "fetch", gitRemote, "refs/heads/"+src.Branch)
	if _, err := b.run(b.workDir, fetch...); err != nil {
		return "", nil, err
	}
	fetched, err := b.run(b.workDir, "rev-parse", "FETCH_HEAD")
	if err != nil {
		return "", nil, err
	}
	if got := strings.TrimSpace(fetched.Stdout); !strings.EqualFold(got, src.HeadSHA) {
		return "", &mergeRefusal{
			Reason: mergeRefusedHeadMoved,
			Detail: "`" + src.Branch + "` is at " + shortSHA(got) + ", not the approved " + shortSHA(src.HeadSHA) + ".",
		}, nil
	}
	if refusal, err := b.verifySource(src); refusal != nil || err != nil {
		return "", refusal, err
	}
	merge := gitConfigArgs(b.project, b.signing)
	merge = append(merge, "merge", "--no-ff", "--no-edit", "-m", mergeMessage(src), src.HeadSHA)
	result, err := b.probeEnv(b.workDir, signingEnv(b.signing), merge...)
	if err != nil {
		return "", nil, err
	}
	if !result.Succeeded() {
		return b.abortConflict()
	}
	head, err := b.run(b.workDir, "rev-parse", "HEAD")
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(head.Stdout), nil, nil
}

// verifySource checks the commits the merge would bring into the target —
// those the approved head carries that the target does not yet — against the
// project's signing policy before anything is merged. The publisher checks
// the whole branch again when it is pushed, but a refusal there names a
// commit and not a change; refusing here names the change.
func (b *branchMerger) verifySource(src mergeSource) (*mergeRefusal, error) {
	err := b.publisher.verifyRange(b.workDir, "HEAD.."+src.HeadSHA)
	var unsigned *UnsignedCommitError
	if !errors.As(err, &unsigned) {
		if err != nil {
			return nil, err
		}
		return b.verifySourceTrailers(src)
	}
	detail := "Commit `" + shortSHA(unsigned.Commit) + "` is not signed by a key this project trusts for it (git signature status " +
		strconv.Quote(unsigned.Status)
	if unsigned.Signer != "" {
		detail += ", signer `" + unsigned.Signer + "`"
	}
	return &mergeRefusal{Reason: mergeRefusedUnsigned, Detail: detail + ")."}, nil
}

// verifySourceTrailers refuses a merge bringing a commit whose message carries
// an AI attribution trailer.
func (b *branchMerger) verifySourceTrailers(src mergeSource) (*mergeRefusal, error) {
	err := b.publisher.verifyTrailersRange(b.workDir, "HEAD.."+src.HeadSHA)
	var attributed *AttributionTrailerError
	if !errors.As(err, &attributed) {
		return nil, err
	}
	return &mergeRefusal{Reason: mergeRefusedAttribution,
		Detail: "Commit `" + shortSHA(attributed.Commit) + "` carries an AI attribution trailer in its message."}, nil
}

// abortConflict names the conflicted files, aborts the merge so the checkout
// is back at the target's head, and answers the refusal.
func (b *branchMerger) abortConflict() (string, *mergeRefusal, error) {
	conflicted, err := b.run(b.workDir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return "", nil, err
	}
	if _, err := b.run(b.workDir, "merge", "--abort"); err != nil {
		return "", nil, err
	}
	files := strings.Fields(conflicted.Stdout)
	detail := "The change conflicts with the target."
	if len(files) > 0 {
		detail += " Conflicted: `" + strings.Join(files, "`, `") + "`."
	}
	return "", &mergeRefusal{Reason: mergeRefusedConflict, Detail: detail}, nil
}

// Push publishes the target and answers the head pushed: a plain push, never
// a force-push (SF-TR-07).
func (b *branchMerger) Push() (string, error) {
	return b.publisher.Push(publishPlan{WorkDir: b.workDir, Branch: b.target, Base: b.target})
}

// Target answers the branch the merger merges into and pushes.
func (b *branchMerger) Target() string {
	return b.target
}

// mergeMessage names the merge commit after the pull request it brings in.
func mergeMessage(src mergeSource) string {
	return "Merge #" + strconv.Itoa(src.PullRequest) + ": " + strings.TrimSpace(src.Title)
}
