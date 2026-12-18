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
// An empty title leaves the title as it is: it is left out of the request, so
// a body-only edit cannot write back a stale title, and with it a stale draft
// marker. It returns the pull request as the forge holds it after the write, and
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
// field, whose prefixes are fixed, marks a pull request draft: GitLab's draft
// markers, matched without regard to case, as the forge matches them. A spaced
// form is listed before its bare form so the space stays with the prefix; the
// first is the one this package writes (gitlabDraftPrefix). Gitea is not
// listed: its prefixes are the server's PULL_REQUEST_WORK_IN_PROGRESS_PREFIXES,
// which an operator may replace, so no list here is known to be the one in
// force.
var draftTitlePrefixes = map[ForgeType][]string{
	ForgeGitLab: {gitlabDraftPrefix, "Draft:", "[Draft] ", "[Draft]", "(Draft) ", "(Draft)"},
}

// keepDraftTitle returns the title to send when current's title is rewritten
// to title on forge, so that the rewrite leaves a draft in draft (SF-TR-05,
// SF-D-25). A Gitea draft keeps its title untouched: the server's draft
// prefixes are configurable, so the marker the title carries is unknown here;
// even a title that starts with a shipped default may carry a longer custom
// marker (`WIP: HOLD`) that a rewrite keeping only the default (`WIP: `) would
// drop, taking the pull request out of draft. On GitLab, whose markers are
// fixed, a draft's new title keeps the prefix current's title carries, and a
// title that already has one is sent as is; a GitLab draft whose title carries
// none of them keeps its title untouched. A pull request that is not draft, or
// a forge with a draft field (GitHub), gets title unchanged.
func keepDraftTitle(forge ForgeType, current ForgePullRequest, title string) string {
	if !current.Draft {
		return title
	}
	if forge == ForgeGitea {
		return current.Title
	}
	prefixes := draftTitlePrefixes[forge]
	if len(prefixes) == 0 {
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
func checkPullRequestEdit(number int) error {
	if number <= 0 {
		return &InvalidInputError{Field: "pull_request", Message: "pull requests are numbered from one"}
	}
	return nil
}

// pullRequestEditBody is the request body of an edit: the body under the
// forge's field name, and the title only when one is to be written.
func pullRequestEditBody(bodyField, title, body string) map[string]string {
	fields := map[string]string{bodyField: body}
	if title != "" {
		fields["title"] = title
	}
	return fields
}

// checkPullRequestEdited reports a write the forge accepted but did not apply.
func checkPullRequestEdited(forge ForgeType, repo RepoRef, number int, title, body string, got *ForgePullRequest) error {
	if got != nil && (title == "" || got.Title == title) && got.Body == body {
		return nil
	}
	want := fmt.Sprintf("title %q and a body of %d bytes", title, len(body))
	if title == "" {
		want = fmt.Sprintf("a body of %d bytes", len(body))
	}
	gotText := "no pull request"
	if got != nil {
		gotText = fmt.Sprintf("title %q and a body of %d bytes", got.Title, len(got.Body))
	}
	return &ForgeWriteNotAppliedError{
		Type:      forge,
		Operation: "EditPullRequest",
		Subject:   fmt.Sprintf("%s#%d", repo, number),
		Want:      want,
		Got:       gotText,
	}
}

// EditPullRequest rewrites a Gitea pull request's body, and its title unless
// title is empty.
func (g *GiteaBackend) EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error) {
	if err := checkPullRequestEdit(number); err != nil {
		return nil, err
	}
	var raw giteaPull
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodPatch,
		path:      repoPath(repo) + "/pulls/" + strconv.Itoa(number),
		body:      pullRequestEditBody("body", title, body),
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

// EditPullRequest rewrites a GitHub pull request's body, and its title unless
// title is empty.
func (g *GitHubBackend) EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error) {
	if err := checkPullRequestEdit(number); err != nil {
		return nil, err
	}
	var raw githubPull
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodPatch,
		path:      pullPath(repo, number),
		body:      pullRequestEditBody("body", title, body),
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

// EditPullRequest rewrites a GitLab merge request's description, and its title
// unless title is empty.
func (g *GitLabBackend) EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error) {
	if err := checkPullRequestEdit(number); err != nil {
		return nil, err
	}
	var raw gitlabMergeRequest
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodPut,
		path:      gitlabMergeRequestPath(repo, number),
		body:      pullRequestEditBody("description", title, body),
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
