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
)

// PullRequestEditor is the optional forge capability to rewrite an open pull
// request's title and body. The epic PR keeps one pull request per epic and
// rewrites its body as lanes land (SF-TR-01, SF-TR-05), so it needs this; a
// forge without it is refused with *ForgeUnsupportedError rather than opening
// a second pull request.
//
// EditPullRequest never changes the head, the base or the state, and sends
// the title as given. Gitea and GitLab have no draft field: they mark a draft
// by a title prefix, so a title write there can change the draft state; a
// caller that must keep it sends no title there (refreshTitle). An empty title
// leaves the title as it is: it is left out of the request, so a body-only
// edit cannot write back a stale title, and with it a stale draft marker. It
// returns the pull request as the forge holds it after the write, and
// *ForgeWriteNotAppliedError when the forge answered but kept the old text.
type PullRequestEditor interface {
	EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error)
}

var (
	_ PullRequestEditor = (*GiteaBackend)(nil)
	_ PullRequestEditor = (*GitHubBackend)(nil)
	_ PullRequestEditor = (*GitLabBackend)(nil)
)

// titleMarksDraft reports whether forge marks a draft by a title prefix
// rather than a draft field: Gitea and GitLab. On such a forge any write of
// the title can change the draft state, and neither edit API takes a
// precondition on the title it replaces.
func titleMarksDraft(forge ForgeType) bool {
	return forge == ForgeGitea || forge == ForgeGitLab
}

// refreshTitle returns the title a refresh of current to title holds, so that
// the refresh never changes the draft state (SF-TR-05, SF-D-25). On a forge
// that marks a draft by a title prefix (titleMarksDraft) it is current's title
// as it is, so the refresh is a body-only edit: a title written there could
// undo a draft change made after the pull request was read (someone marking it
// ready, or draft, between the read and the write), and on Gitea the server's
// configurable prefixes leave even a kept marker unknown. On a forge with a
// draft field (GitHub) the title does not touch the draft state, and it is
// title.
func refreshTitle(forge ForgeType, current ForgePullRequest, title string) string {
	if titleMarksDraft(forge) {
		return current.Title
	}
	return title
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
