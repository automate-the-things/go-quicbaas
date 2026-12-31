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
	"context"
	"fmt"
	"strings"
)

// EpicPRResult is what one EpicPR call did.
type EpicPRResult struct {
	// PullRequest is the epic's one pull request as the forge holds it.
	PullRequest *ForgePullRequest
	// Created is true when this call opened it.
	Created bool
	// Updated is true when this call rewrote its title or body.
	Updated bool
}

// EpicPR gives an epic its one pull request from `issue/<n>-<slug>`
// (SF-TR-01). When an open pull request from the epic branch of repo already
// exists, its body, and on GitHub its title, are brought up to date
// (SF-TR-05) and nothing is opened; when none exists, one is opened from
// EpicPullRequestSpec, draft until it is labelled ready. A call with nothing to change makes no write,
// so the per-tick pass (#1694) may call it every tick.
//
// EpicPR opens no `train/` branch or pull request, pushes nothing and never
// changes an existing pull request's head, base, draft flag or labels. On
// Gitea and GitLab, which mark a draft by a title prefix and whose edit APIs
// take no precondition on the title, the refresh never writes the title
// (refreshTitle): a title write could undo a draft change made after the
// pull request was read, in either direction, and Gitea's prefixes are the
// server's. There only the body is brought up to date; on GitHub, which has a
// draft field, the title is too. An edit after which the forge holds a draft
// as ready for review is reported as *ForgeWriteNotAppliedError. An edit that
// changes only the body sends no title. It refuses, without a write: an input EpicPullRequestSpec refuses (no backup
// ref among them, SF-TR-03); an open pull request from the epic branch into
// another base; more than one open pull request from the epic branch; and a
// forge that cannot edit a pull request (*ForgeUnsupportedError), rather than
// opening a second one. A pull request whose head is a fork's branch of the
// same name is not the epic's.
func EpicPR(ctx context.Context, forge ForgeBackend, repo RepoRef, in EpicPRInput) (*EpicPRResult, error) {
	if forge == nil {
		return nil, &InvalidInputError{Field: "forge", Message: "an epic pull request needs a forge"}
	}
	if strings.TrimSpace(repo.Owner) == "" || strings.TrimSpace(repo.Repo) == "" {
		return nil, &InvalidInputError{Field: "repo", Message: "an epic pull request needs its repository"}
	}
	in.Forge = forge.Type()
	spec, err := EpicPullRequestSpec(in)
	if err != nil {
		return nil, err
	}
	pulls, err := forge.ListOpenPullRequests(ctx, repo)
	if err != nil {
		return nil, err
	}
	var found []ForgePullRequest
	for _, pr := range pulls {
		if isEpicPull(repo, spec.HeadRef, pr) {
			found = append(found, pr)
		}
	}
	switch len(found) {
	case 0:
		created, err := forge.CreatePullRequest(ctx, repo, spec)
		if err != nil {
			return nil, err
		}
		return &EpicPRResult{PullRequest: created, Created: true}, nil
	case 1:
	default:
		return nil, &InvalidInputError{
			Field:   "head_ref",
			Message: fmt.Sprintf("%d open pull requests come from %s; an epic has one", len(found), spec.HeadRef),
		}
	}
	current := found[0]
	if current.BaseRef != spec.BaseRef {
		return nil, &InvalidInputError{
			Field: "base",
			Message: fmt.Sprintf("pull request #%d from %s merges into %s, not %s",
				current.Number, spec.HeadRef, current.BaseRef, spec.BaseRef),
		}
	}
	// On Gitea and GitLab the title is the draft marker: the refresh keeps
	// it as the forge holds it, so it cannot change the draft state.
	title := refreshTitle(forge.Type(), current, spec.Title)
	if current.Title == title && current.Body == spec.Body {
		return &EpicPRResult{PullRequest: &current}, nil
	}
	editor, ok := forge.(PullRequestEditor)
	if !ok {
		return nil, &ForgeUnsupportedError{Type: forge.Type(), Capability: "EditPullRequest"}
	}
	// A body-only edit sends no title, so it cannot write back a stale one.
	sendTitle := title
	if title == current.Title {
		sendTitle = ""
	}
	edited, err := editor.EditPullRequest(ctx, repo, current.Number, sendTitle, spec.Body)
	if err != nil {
		return nil, err
	}
	if sendTitle != "" && current.Draft && !edited.Draft {
		return nil, &ForgeWriteNotAppliedError{
			Type:      forge.Type(),
			Operation: "EpicPR",
			Subject:   fmt.Sprintf("%s#%d", repo, current.Number),
			Want:      "draft",
			Got:       "ready for review",
		}
	}
	return &EpicPRResult{PullRequest: edited, Updated: true}, nil
}

// isEpicPull reports whether pr is an open pull request from the epic branch
// head of repo itself. A branch name alone does not identify a source: a fork
// can carry one with the same name, and a zero HeadRepo (a deleted fork) is
// never the epic's.
func isEpicPull(repo RepoRef, head string, pr ForgePullRequest) bool {
	return strings.EqualFold(pr.State, "open") && !pr.Merged &&
		pr.HeadRef == head &&
		strings.EqualFold(pr.HeadRepo.Owner, repo.Owner) &&
		strings.EqualFold(pr.HeadRepo.Repo, repo.Repo)
}
