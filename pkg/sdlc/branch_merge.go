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

// mergeRefusalReason says why a head was not merged onto a branch. Its values
// are the train's ejection reasons, so the train maps one to the other by
// conversion.
type mergeRefusalReason string

const (
	// mergeRefusedHeadMoved: the branch is no longer at the approved head.
	mergeRefusedHeadMoved mergeRefusalReason = "head_moved"

	// mergeRefusedUnsigned: a commit the head brings is not signed by a key
	// the project trusts for it.
	mergeRefusedUnsigned mergeRefusalReason = "unsigned"

	// mergeRefusedAttribution: a commit the head brings carries an AI
	// attribution trailer in its message.
	mergeRefusedAttribution mergeRefusalReason = "attribution"

	// mergeRefusedConflict: the head conflicts with the branch; the merge was
	// aborted.
	mergeRefusedConflict mergeRefusalReason = "conflict"
)

// mergeRefusal is a head the merge refused, and why, in words a person reads.
type mergeRefusal struct {
	Reason mergeRefusalReason
	Detail string
}

// branchMergeHead is one approved head to merge: the branch it is fetched by,
// the commit that was approved, and the merge commit's message.
type branchMergeHead struct {
	Branch  string
	HeadSHA string
	Message string
}

// branchMerger is the signed no-fast-forward merge of an approved head onto the
// branch checked out in workDir.
type branchMerger struct {
	// steps is the caller's evidence: every command the merge runs is
	// recorded there, so it is a pointer to the caller's, never a copy.
	steps *gitSteps

	// publisher refreshes the forge credential and verifies signatures and
	// trailers.
	publisher *publisher

	// project is the project the branch belongs to.
	project *orchestration.Project

	// signing signs the merge commit.
	signing *SigningSession

	// workDir is the checkout the merge runs in.
	workDir string
}

// merge merges head onto the checked-out branch and answers the new head, or
// the refusal, or an error. A refusal is never an error.
//
// THE FETCH IS BY BRANCH AND THE HEAD IS CHECKED AFTER. A forge serves a
// branch; whether it serves an arbitrary commit depends on server settings the
// module does not control. So the branch is fetched and what arrived is
// compared with the approved head: a branch that moved on is a change whose
// approval no longer covers what would ride, and it is ejected for the gate to
// judge again.
//
// A CONFLICT IS ABORTED, NEVER RESOLVED. Resolving it would put a line in the
// train that no reviewer approved; the change is ejected with the conflicted
// files named, and its worker merges the target into its own branch.
func (m *branchMerger) merge(head branchMergeHead) (string, *mergeRefusal, error) {
	if err := m.publisher.refreshCredential(); err != nil {
		return "", nil, err
	}
	fetch := credentialHelperArgs(m.project.Git.RepoURL)
	fetch = append(fetch, "fetch", gitRemote, "refs/heads/"+head.Branch)
	if _, err := m.steps.run(m.workDir, fetch...); err != nil {
		return "", nil, err
	}
	fetched, err := m.steps.run(m.workDir, "rev-parse", "FETCH_HEAD")
	if err != nil {
		return "", nil, err
	}
	if got := strings.TrimSpace(fetched.Stdout); !strings.EqualFold(got, head.HeadSHA) {
		return "", &mergeRefusal{
			Reason: mergeRefusedHeadMoved,
			Detail: "`" + head.Branch + "` is at " + shortSHA(got) + ", not the approved " + shortSHA(head.HeadSHA) + ".",
		}, nil
	}
	if refusal, err := m.verifyHead(head); refusal != nil || err != nil {
		return "", refusal, err
	}
	merge := gitConfigArgs(m.project, m.signing)
	merge = append(merge, "merge", "--no-ff", "--no-edit", "-m", head.Message, head.HeadSHA)
	result, err := m.steps.probeEnv(m.workDir, signingEnv(m.signing), merge...)
	if err != nil {
		return "", nil, err
	}
	if !result.Succeeded() {
		return m.abortConflict()
	}
	merged, err := m.steps.run(m.workDir, "rev-parse", "HEAD")
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(merged.Stdout), nil, nil
}

// verifyHead checks the commits the head would bring onto the branch — those
// its approved head carries that the branch does not yet — against the
// project's trusted signing keys, before anything is merged.
//
// A CAR IS JUDGED BY ITS OWN COMMITS, AND ALONE. The same check runs again on
// the whole branch when the train is pushed, but a refusal there names a
// commit and not a change, so the whole train was abandoned and rebuilt,
// identically, for ever (go-luks2 PR #210, 2026-09-25). Checked here, the one
// change that carries an untrusted commit is ejected with the commit named and
// the rest of the train rides on.
//
// Attribution trailers are judged per car for the same reason: the push
// refuses a commit whose message carries one, so a car that brings one is
// ejected here, named, and the rest of the train rides on.
func (m *branchMerger) verifyHead(head branchMergeHead) (*mergeRefusal, error) {
	err := m.publisher.verifyRange(m.workDir, "HEAD.."+head.HeadSHA)
	var unsigned *UnsignedCommitError
	if !errors.As(err, &unsigned) {
		if err != nil {
			return nil, err
		}
		return m.verifyHeadTrailers(head)
	}
	detail := "Commit `" + shortSHA(unsigned.Commit) + "` is not signed by a key this project trusts for it (git signature status " +
		strconv.Quote(unsigned.Status)
	if unsigned.Signer != "" {
		detail += ", signer `" + unsigned.Signer + "`"
	}
	return &mergeRefusal{Reason: mergeRefusedUnsigned, Detail: detail + ")."}, nil
}

// verifyHeadTrailers refuses a head bringing a commit whose message carries an
// AI attribution trailer.
func (m *branchMerger) verifyHeadTrailers(head branchMergeHead) (*mergeRefusal, error) {
	err := m.publisher.verifyTrailersRange(m.workDir, "HEAD.."+head.HeadSHA)
	var attributed *AttributionTrailerError
	if !errors.As(err, &attributed) {
		return nil, err
	}
	return &mergeRefusal{Reason: mergeRefusedAttribution,
		Detail: "Commit `" + shortSHA(attributed.Commit) + "` carries an AI attribution trailer in its message."}, nil
}

// abortConflict names the conflicted files, aborts the merge so the branch is
// exactly as it was before this change, and answers the refusal.
func (m *branchMerger) abortConflict() (string, *mergeRefusal, error) {
	conflicted, err := m.steps.run(m.workDir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return "", nil, err
	}
	if _, err := m.steps.run(m.workDir, "merge", "--abort"); err != nil {
		return "", nil, err
	}
	files := strings.Fields(conflicted.Stdout)
	detail := "The change conflicts with the target and the changes queued before it."
	if len(files) > 0 {
		detail += " Conflicted: `" + strings.Join(files, "`, `") + "`."
	}
	return "", &mergeRefusal{Reason: mergeRefusedConflict, Detail: detail}, nil
}
