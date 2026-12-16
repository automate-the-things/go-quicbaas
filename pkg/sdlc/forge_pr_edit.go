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
	"net/http"
	"strconv"
	"strings"
)

// PullRequestEditor is the optional forge capability to rewrite an open pull
// request's title and body. The epic PR keeps one pull request per epic and
// rewrites its body as lanes land (SF-TR-01, SF-TR-05), so it needs this; a
// forge without it is refused with *ForgeUnsupportedError rather than opening
// a second pull request.
//
// EditPullRequest never changes the head, the base or the state, and sends
// the title as given. Gitea and GitLab have no draft field: they mark a draft
// by a title prefix, so a title without it takes the pull request out of
// draft. A caller that rewrites a draft's title sends keepDraftTitle's title.
// It returns the pull request as the forge holds it after the write, and
// *ForgeWriteNotAppliedError when the forge answered but kept the old text.
type PullRequestEditor interface {
	EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error)
}

var (
	_ PullRequestEditor = (*GiteaBackend)(nil)
	_ PullRequestEditor = (*GitHubBackend)(nil)
	_ PullRequestEditor = (*GitLabBackend)(nil)
)

// draftTitlePrefixes are the title prefixes by which a forge without a draft
// field marks a pull request draft: Gitea's shipped default
// PULL_REQUEST_WORK_IN_PROGRESS_PREFIXES and GitLab's draft markers, matched
// without regard to case, as the forges match them. A spaced form is listed
// before its bare form so the space stays with the prefix; the first is the
// one this package writes (giteaDraftPrefix, gitlabDraftPrefix).
var draftTitlePrefixes = map[ForgeType][]string{
	ForgeGitea:  {giteaDraftPrefix + " ", giteaDraftPrefix, "[WIP] ", "[WIP]"},
	ForgeGitLab: {gitlabDraftPrefix, "Draft:", "[Draft] ", "[Draft]", "(Draft) ", "(Draft)"},
}

// keepDraftTitle returns the title to send when current's title is rewritten
// to title on forge, so that the rewrite leaves a draft in draft (SF-TR-05,
// SF-D-25). On a forge that marks a draft by a title prefix, a draft's new
// title keeps the prefix current's title carries; a title that already has a
// known prefix is sent as is. A draft whose title carries none of the known
// prefixes is marked by one the server was configured with (Gitea's
// PULL_REQUEST_WORK_IN_PROGRESS_PREFIXES): its marker is unknown here, so its
// title is returned untouched rather than given a default prefix the server
// may not recognise, which would take it out of draft. A pull request that is
// not draft, or a forge with a draft field (GitHub), gets title unchanged.
func keepDraftTitle(forge ForgeType, current ForgePullRequest, title string) string {
	prefixes := draftTitlePrefixes[forge]
	if !current.Draft || len(prefixes) == 0 {
		return title
	}
	for _, prefix := range prefixes {
		if hasPrefixFold(current.Title, prefix) {
			for _, own := range prefixes {
				if hasPrefixFold(title, own) {
					return title
				}
			}
			return current.Title[:len(prefix)] + title
		}
	}
	return current.Title
}

// hasPrefixFold reports whether s begins with prefix, ignoring case.
func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// checkPullRequestEdit refuses an edit before any request is sent.
func checkPullRequestEdit(number int, title string) error {
	if number <= 0 {
		return &InvalidInputError{Field: "pull_request", Message: "pull requests are numbered from one"}
	}
	if title == "" {
		return &InvalidInputError{Field: "title", Message: "a pull request needs a title"}
	}
	return nil
}

// checkPullRequestEdited reports a write the forge accepted but did not apply.
func checkPullRequestEdited(forge ForgeType, repo RepoRef, number int, title, body string, got *ForgePullRequest) error {
	if got != nil && got.Title == title && got.Body == body {
		return nil
	}
	gotText := "no pull request"
	if got != nil {
		gotText = fmt.Sprintf("title %q and a body of %d bytes", got.Title, len(got.Body))
	}
	return &ForgeWriteNotAppliedError{
		Type:      forge,
		Operation: "EditPullRequest",
		Subject:   fmt.Sprintf("%s#%d", repo, number),
		Want:      fmt.Sprintf("title %q and a body of %d bytes", title, len(body)),
		Got:       gotText,
	}
}

// EditPullRequest rewrites a Gitea pull request's title and body.
func (g *GiteaBackend) EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error) {
	if err := checkPullRequestEdit(number, title); err != nil {
		return nil, err
	}
	var raw giteaPull
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodPatch,
		path:      repoPath(repo) + "/pulls/" + strconv.Itoa(number),
		body:      map[string]string{"title": title, "body": body},
		out:       &raw,
		operation: "EditPullRequest",
	}); err != nil {
		return nil, err
	}
	pr := raw.toForgePullRequest()
	if err := checkPullRequestEdited(ForgeGitea, repo, number, title, body, pr); err != nil {
		return nil, err
	}
	return pr, nil
}

// EditPullRequest rewrites a GitHub pull request's title and body.
func (g *GitHubBackend) EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error) {
	if err := checkPullRequestEdit(number, title); err != nil {
		return nil, err
	}
	var raw githubPull
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodPatch,
		path:      pullPath(repo, number),
		body:      map[string]string{"title": title, "body": body},
		out:       &raw,
		operation: "EditPullRequest",
	}); err != nil {
		return nil, err
	}
	pr := raw.toForgePullRequest()
	if err := checkPullRequestEdited(ForgeGitHub, repo, number, title, body, pr); err != nil {
		return nil, err
	}
	return pr, nil
}

// EditPullRequest rewrites a GitLab merge request's title and description.
func (g *GitLabBackend) EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error) {
	if err := checkPullRequestEdit(number, title); err != nil {
		return nil, err
	}
	var raw gitlabMergeRequest
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodPut,
		path:      gitlabMergeRequestPath(repo, number),
		body:      map[string]string{"title": title, "description": body},
		out:       &raw,
		operation: "EditPullRequest",
	}); err != nil {
		return nil, err
	}
	pr := raw.toForgePullRequest(repo)
	if err := checkPullRequestEdited(ForgeGitLab, repo, number, title, body, pr); err != nil {
		return nil, err
	}
	return pr, nil
}
