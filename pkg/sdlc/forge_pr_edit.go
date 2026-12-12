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
// EditPullRequest never changes the head, the base, the draft flag or the
// state. It returns the pull request as the forge holds it after the write,
// and *ForgeWriteNotAppliedError when the forge answered but kept the old
// text.
type PullRequestEditor interface {
	EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error)
}

var (
	_ PullRequestEditor = (*GiteaBackend)(nil)
	_ PullRequestEditor = (*GitHubBackend)(nil)
	_ PullRequestEditor = (*GitLabBackend)(nil)
)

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
