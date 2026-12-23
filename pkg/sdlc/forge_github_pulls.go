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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// =============================================================================
// GitHub: branches, tags and pull requests
// =============================================================================

// maxTagPeels bounds how many annotated-tag objects GetTag follows to reach a
// commit. A tag of a tag is legal git and rare; a chain longer than this is a
// repository nobody should be releasing from.
const maxTagPeels = 4

// errGitHubTagChain reports a tag that did not resolve to a commit within
// maxTagPeels hops.
var errGitHubTagChain = errors.New("tag does not resolve to a commit")

// githubRef is a git reference as GitHub's git database API reports it.
type githubRef struct {
	Ref    string `json:"ref"`
	Object struct {
		SHA  string `json:"sha"`
		Type string `json:"type"`
	} `json:"object"`
}

type githubBranch struct {
	Name   string `json:"name"`
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

// refPath escapes a ref name segment by segment: GitHub addresses a branch
// such as "issue/617-x" with its slashes intact.
func refPath(name string) string {
	return giteaContentsPath(name)
}

// GetTag returns one tag, peeled to the commit it names.
//
// An annotated tag's ref points at a tag object rather than a commit, and a
// release check comparing that SHA to a commit would never match.
func (g *GitHubBackend) GetTag(ctx context.Context, repo RepoRef, tag string) (*ForgeTag, error) {
	if strings.TrimSpace(tag) == "" {
		return nil, &InvalidInputError{Field: "tag", Message: "a tag read names the tag"}
	}
	var ref githubRef
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodGet,
		path:      repoPath(repo) + "/git/ref/tags/" + refPath(tag),
		out:       &ref,
		operation: "GetTag",
	}); err != nil {
		return nil, err
	}
	object := ref.Object
	for peel := 0; object.Type == "tag"; peel++ {
		if peel == maxTagPeels {
			return nil, backendError("GetTag", errGitHubTagChain)
		}
		var annotated struct {
			Object struct {
				SHA  string `json:"sha"`
				Type string `json:"type"`
			} `json:"object"`
		}
		if err := g.do(ctx, forgeRequest{
			method:    http.MethodGet,
			path:      repoPath(repo) + "/git/tags/" + url.PathEscape(object.SHA),
			out:       &annotated,
			operation: "GetTag",
		}); err != nil {
			return nil, err
		}
		object = annotated.Object
	}
	return &ForgeTag{Name: tag, SHA: object.SHA}, nil
}

// CreateBranch creates a branch at fromRef and verifies it by reading it back.
//
// GitHub creates a ref from a SHA, not from a ref name, so fromRef is resolved
// to its commit first; a fromRef that names nothing is a 404 there.
func (g *GitHubBackend) CreateBranch(ctx context.Context, repo RepoRef, name, fromRef string) (*ForgeBranch, error) {
	if name == "" {
		return nil, &InvalidInputError{Field: "name", Message: "a branch must be named"}
	}
	if fromRef == "" {
		return nil, &InvalidInputError{Field: "from_ref", Message: "a branch must be cut from somewhere"}
	}

	var commit struct {
		SHA string `json:"sha"`
	}
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodGet,
		path:      repoPath(repo) + "/commits/" + url.PathEscape(fromRef),
		out:       &commit,
		operation: "ResolveRef",
	}); err != nil {
		return nil, err
	}
	if commit.SHA == "" {
		return nil, &IncompleteResponseError{Op: "ResolveRef " + repo.String() + " " + fromRef, Missing: "sha"}
	}

	if err := g.do(ctx, forgeRequest{
		method:    http.MethodPost,
		path:      repoPath(repo) + "/git/refs",
		body:      map[string]string{"ref": "refs/heads/" + name, "sha": commit.SHA},
		operation: "CreateBranch",
	}); err != nil {
		return nil, err
	}

	branch, err := g.GetBranch(ctx, repo, name)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, &ForgeWriteNotAppliedError{
				Type:      ForgeGitHub,
				Operation: "CreateBranch",
				Subject:   repo.String() + " " + name,
				Want:      "branch present",
				Got:       "absent",
			}
		}
		return nil, err
	}
	return branch, nil
}

// GetBranch returns one branch.
func (g *GitHubBackend) GetBranch(ctx context.Context, repo RepoRef, name string) (*ForgeBranch, error) {
	var raw githubBranch
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodGet,
		path:      repoPath(repo) + "/branches/" + refPath(name),
		out:       &raw,
		operation: "GetBranch",
	}); err != nil {
		return nil, err
	}
	return &ForgeBranch{Name: raw.Name, SHA: raw.Commit.SHA}, nil
}

// DeleteBranch removes a branch and verifies its absence. An already-absent
// branch succeeds: GitHub answers 422 "Reference does not exist" for it, and
// 404 when the repository's settings already deleted it on merge.
func (g *GitHubBackend) DeleteBranch(ctx context.Context, repo RepoRef, name string) error {
	err := g.do(ctx, forgeRequest{
		method:    http.MethodDelete,
		path:      repoPath(repo) + "/git/refs/heads/" + refPath(name),
		operation: "DeleteBranch",
	})
	if err != nil && !errors.Is(err, ErrNotFound) && forgeStatusOf(err) != http.StatusUnprocessableEntity {
		return err
	}

	if _, err := g.GetBranch(ctx, repo, name); err == nil {
		return &ForgeWriteNotAppliedError{
			Type:      ForgeGitHub,
			Operation: "DeleteBranch",
			Subject:   repo.String() + " " + name,
			Want:      "absent",
			Got:       "branch present",
		}
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

type githubPull struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state"`
	Head   struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo *struct {
			Name  string      `json:"name"`
			Owner *githubUser `json:"owner"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
	User     *githubUser `json:"user"`
	Draft    bool        `json:"draft"`
	Merged   bool        `json:"merged"`
	MergedAt *time.Time  `json:"merged_at"`
	MergeSHA string      `json:"merge_commit_sha"`

	// Mergeable is null while GitHub is still computing it.
	Mergeable *bool         `json:"mergeable"`
	HTMLURL   string        `json:"html_url"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
	Labels    []githubLabel `json:"labels"`
}

// toForgePullRequest converts GitHub's shape to the module's.
//
// Two fields need care. The listing route omits "merged" and carries only
// merged_at, so either marks a merge. And GitHub fills merge_commit_sha on an
// OPEN pull request with its test merge, so the SHA is reported only once the
// pull request is merged — otherwise mergeLanded would read an open pull
// request as landed.
func (p *githubPull) toForgePullRequest() *ForgePullRequest {
	var headRepo RepoRef
	if p.Head.Repo != nil && p.Head.Repo.Owner != nil {
		headRepo = RepoRef{Owner: p.Head.Repo.Owner.Login, Repo: p.Head.Repo.Name}
	}
	var author string
	if p.User != nil {
		author = p.User.Login
	}
	merged := p.Merged || p.MergedAt != nil
	var mergeSHA string
	if merged {
		mergeSHA = p.MergeSHA
	}
	pull := &ForgePullRequest{
		HeadRepo:  headRepo,
		Author:    author,
		Number:    p.Number,
		Title:     p.Title,
		Body:      p.Body,
		State:     p.State,
		HeadRef:   p.Head.Ref,
		HeadSHA:   p.Head.SHA,
		BaseRef:   p.Base.Ref,
		Draft:     p.Draft,
		Merged:    merged,
		MergeSHA:  mergeSHA,
		Mergeable: p.Mergeable != nil && *p.Mergeable,
		URL:       p.HTMLURL,
		Created:   p.CreatedAt,
		Updated:   p.UpdatedAt,
	}
	for _, label := range p.Labels {
		pull.Labels = append(pull.Labels, label.Name)
	}
	return pull
}

// pullPath renders the API path of one pull request.
func pullPath(repo RepoRef, number int) string {
	return repoPath(repo) + "/pulls/" + strconv.Itoa(number)
}

// ListOpenPullRequests returns every open pull request on the repository.
func (g *GitHubBackend) ListOpenPullRequests(ctx context.Context, repo RepoRef) ([]ForgePullRequest, error) {
	query := url.Values{}
	query.Set("state", "open")
	var pulls []ForgePullRequest
	err := forgePages(ctx, &g.forgeHTTP, forgeListing{
		operation: "ListOpenPullRequests",
		path:      repoPath(repo) + "/pulls",
		query:     query,
		maxPages:  maxIssuePages,
		exhausted: backendError("ListOpenPullRequests", errOpenPullPagesExhausted),
	}, func(page []githubPull) bool {
		for i := range page {
			pulls = append(pulls, *page[i].toForgePullRequest())
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return pulls, nil
}

// CreatePullRequest opens a pull request — or adopts the one already open for
// the same head -> base — and verifies it by reading it back. See the Gitea
// adapter and openPullRequest for why adoption is the idempotency.
func (g *GitHubBackend) CreatePullRequest(ctx context.Context, repo RepoRef, spec PullRequestSpec) (*ForgePullRequest, error) {
	switch {
	case spec.Title == "":
		return nil, &InvalidInputError{Field: "title", Message: "a pull request must be titled"}
	case spec.HeadRef == "":
		return nil, &InvalidInputError{Field: "head_ref", Message: "a pull request must name its source branch"}
	case spec.BaseRef == "":
		return nil, &InvalidInputError{Field: "base_ref", Message: "a pull request must name its target branch"}
	}

	number, err := g.openPullRequest(ctx, g, repo, spec, func(ctx context.Context) (int, error) {
		return g.postPullRequest(ctx, repo, spec)
	})
	if err != nil {
		return nil, err
	}

	pull, err := g.GetPullRequest(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	if spec.Draft && !pull.Draft {
		return nil, &ForgeWriteNotAppliedError{
			Type:      ForgeGitHub,
			Operation: "CreatePullRequest",
			Subject:   fmt.Sprintf("%s#%d", repo, number),
			Want:      "draft",
			Got:       "ready for review",
		}
	}
	if pull.HeadRef != spec.HeadRef || pull.BaseRef != spec.BaseRef {
		return nil, &ForgeWriteNotAppliedError{
			Type:      ForgeGitHub,
			Operation: "CreatePullRequest",
			Subject:   fmt.Sprintf("%s#%d", repo, number),
			Want:      spec.HeadRef + " -> " + spec.BaseRef,
			Got:       pull.HeadRef + " -> " + pull.BaseRef,
		}
	}

	if len(spec.Labels) > 0 {
		if err := g.SetIssueLabels(ctx, repo, number, spec.Labels); err != nil {
			return nil, err
		}
		pull, err = g.GetPullRequest(ctx, repo, number)
		if err != nil {
			return nil, err
		}
	}
	return pull, nil
}

// postPullRequest sends one create and returns the number GitHub assigned.
// Unlike Gitea, GitHub takes draft as a field of the create.
func (g *GitHubBackend) postPullRequest(ctx context.Context, repo RepoRef, spec PullRequestSpec) (int, error) {
	var created githubPull
	if err := g.do(ctx, forgeRequest{
		method: http.MethodPost,
		path:   repoPath(repo) + "/pulls",
		body: map[string]any{
			"title": spec.Title,
			"body":  spec.Body,
			"head":  spec.HeadRef,
			"base":  spec.BaseRef,
			"draft": spec.Draft,
		},
		out:       &created,
		operation: "CreatePullRequest",
	}); err != nil {
		return 0, err
	}
	if created.Number == 0 {
		return 0, &ForgeWriteNotAppliedError{
			Type:      ForgeGitHub,
			Operation: "CreatePullRequest",
			Subject:   repo.String() + " " + spec.HeadRef + " -> " + spec.BaseRef,
			Want:      "a pull request number",
			Got:       "none",
		}
	}
	return created.Number, nil
}

// GetPullRequest returns one pull request.
func (g *GitHubBackend) GetPullRequest(ctx context.Context, repo RepoRef, number int) (*ForgePullRequest, error) {
	var raw githubPull
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodGet,
		path:      pullPath(repo, number),
		out:       &raw,
		operation: "GetPullRequest",
	}); err != nil {
		return nil, err
	}
	return raw.toForgePullRequest(), nil
}

// ClosePullRequest closes a pull request without merging it, verified by
// read-back. A pull request that is already closed or merged is left as it is.
func (g *GitHubBackend) ClosePullRequest(ctx context.Context, repo RepoRef, number int) error {
	if number <= 0 {
		return &InvalidInputError{Field: "pull_request", Message: "pull requests are numbered from one"}
	}
	current, err := g.GetPullRequest(ctx, repo, number)
	if err != nil {
		return err
	}
	if pullRequestStateFor(current) != PullRequestOpen {
		return nil
	}
	if err := g.do(ctx, forgeRequest{
		method:    http.MethodPatch,
		path:      pullPath(repo, number),
		body:      map[string]string{"state": "closed"},
		operation: "ClosePullRequest",
	}); err != nil {
		return err
	}
	closed, err := g.GetPullRequest(ctx, repo, number)
	if err != nil {
		return err
	}
	if pullRequestStateFor(closed) == PullRequestOpen {
		return &ForgeWriteNotAppliedError{
			Type:      ForgeGitHub,
			Operation: "ClosePullRequest",
			Subject:   fmt.Sprintf("%s#%d", repo, number),
			Want:      "closed",
			Got:       "state " + closed.State,
		}
	}
	return nil
}

// githubMergeMethods maps a MergeStrategy's forge-neutral method name onto
// GitHub's merge_method. Anything absent is refused rather than substituted.
var githubMergeMethods = map[string]string{
	"squash": "squash",
	"merge":  "merge",
	"rebase": "rebase",
}

// MergePullRequest merges according to spec, refusing when the head has moved
// past the tree the caller approved.
//
// expectedHead is sent as "sha", which makes GITHUB refuse the merge with 409
// if the branch moved — the authoritative guard, decided where the race is.
// That refusal becomes HeadMovedError and is never retried. The read before it
// only fails early with both commits named. A 405 ("not mergeable") is
// ForgeNotReadyError, which the caller's bounded merge retry handles.
func (g *GitHubBackend) MergePullRequest(ctx context.Context, repo RepoRef, number int, spec MergeSpec, expectedHead string) error {
	method, ok := githubMergeMethods[strings.ToLower(strings.TrimSpace(spec.Method))]
	if !ok {
		return &ForgeUnsupportedError{Type: ForgeGitHub, Capability: "merge method " + spec.Method}
	}
	if expectedHead == "" {
		return &InvalidInputError{
			Field:   "expected_head",
			Message: "a merge must name the tree that was approved, or a later commit lands on an older review",
		}
	}

	subject := repo.String() + "#" + strconv.Itoa(number)
	pull, err := g.GetPullRequest(ctx, repo, number)
	if err != nil {
		return err
	}
	if mergeLanded(pull) {
		// A merge that landed under an earlier, unanswered attempt still owes
		// its branch cleanup.
		return deleteMergedSource(ctx, g, repo, pull, spec)
	}
	if pull.HeadSHA != expectedHead {
		return &HeadMovedError{Subject: subject, Reviewed: shortSHA(expectedHead), Current: shortSHA(pull.HeadSHA)}
	}

	body := map[string]any{
		"merge_method": method,
		"sha":          expectedHead,
	}
	if spec.CommitTitle != "" {
		body["commit_title"] = spec.CommitTitle
	}
	if spec.CommitMessage != "" {
		body["commit_message"] = spec.CommitMessage
	}
	err = g.do(ctx, forgeRequest{
		method:    http.MethodPut,
		path:      pullPath(repo, number) + "/merge",
		body:      body,
		operation: "MergePullRequest",
	})
	var moved *HeadMovedError
	switch {
	case errors.As(err, &moved):
		return g.headMoved(ctx, g, repo, number, expectedHead)
	case errors.Is(err, ErrForgeUnanswered) || forgeInternalError(err):
		if err := g.reconcileMerge(ctx, g, repo, number, err); err != nil {
			return err
		}
	case err != nil:
		return err
	}

	merged, err := g.GetPullRequest(ctx, repo, number)
	if err != nil {
		return err
	}
	if !merged.Merged {
		return &ForgeWriteNotAppliedError{
			Type:      ForgeGitHub,
			Operation: "MergePullRequest",
			Subject:   subject,
			Want:      "merged",
			Got:       "state " + merged.State,
		}
	}
	return deleteMergedSource(ctx, g, repo, merged, spec)
}

// =============================================================================
// ArmMerge and DisarmMerge: GitHub's merge queue and auto-merge (plan #2364 S3)
// =============================================================================
//
// REST v3 has no route to either, so both go through GraphQL beside REST on
// the same token. Every mutation pins the head with expectedHeadOid, so
// GitHub refuses one that has moved; nothing is armed unpinned.

// githubGraphQLEndpoint is GitHub's GraphQL route for a REST root: a GitHub
// Enterprise root ".../api/v3" maps to the same host's ".../api/graphql",
// and https://api.github.com to https://api.github.com/graphql.
func githubGraphQLEndpoint(baseURL string) string {
	base := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(base, "/api/v3") {
		return strings.TrimSuffix(base, "/v3") + "/graphql"
	}
	return base + "/graphql"
}

// githubGraphQLError is a GraphQL answer that carried errors: HTTP 200 with
// an "errors" array. It names GitHub's messages and never the credential.
type githubGraphQLError struct {
	Operation string
	Messages  []string
	// Types are GitHub's error types ("NOT_FOUND", "FORBIDDEN", ...), one
	// per error that carried one.
	Types []string
}

// notFound reports whether GitHub said the object does not exist.
func (e *githubGraphQLError) notFound() bool {
	return slices.Contains(e.Types, "NOT_FOUND")
}

// Error implements the error interface.
func (e *githubGraphQLError) Error() string {
	return "sdlc: github GraphQL " + e.Operation + ": " + strings.Join(e.Messages, "; ")
}

// githubGraphQL posts one GraphQL document and decodes its data into out.
// operation is "github.GraphQLRead" for a read and the verb's name for a
// mutation; each keys its own write policy, so a read replays and a
// mutation that goes unanswered is never repeated.
//
// field is the top-level data field the document asks for. An answer
// without it, or with it null, is an IncompleteResponseError: an empty
// body, an empty object or null data never counts as a mutation GitHub
// confirmed, nor as a read that found nothing.
//
// The answer is read from the forge layer's SCRUBBED copy of the body:
// GitHub answers application errors with HTTP 200, and a message that
// echoes the credential this request resolved must not reach an error.
func (g *GitHubBackend) githubGraphQL(ctx context.Context, operation, query string, vars map[string]any, field string, out any) error {
	var answer struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"errors"`
	}
	endpoint := githubGraphQLEndpoint(g.baseURL)
	payload := map[string]any{"query": query, "variables": vars}
	// A mutation keys its own write policy by its verb's name, and a read by
	// github.GraphQLRead, which replays. Each request names its operation
	// literally so the write-policy table can be checked against every
	// request. Any other name is refused before anything is sent: a new
	// mutation must add its own case and policy, never fall back to the
	// replayable read policy.
	var body []byte
	var req forgeRequest
	switch operation {
	case "ArmMerge":
		req = forgeRequest{method: http.MethodPost, path: "/graphql", endpoint: endpoint, body: payload, raw: &body, operation: "ArmMerge"}
	case "DisarmMerge":
		req = forgeRequest{method: http.MethodPost, path: "/graphql", endpoint: endpoint, body: payload, raw: &body, operation: "DisarmMerge"}
	case "github.GraphQLRead":
		req = forgeRequest{method: http.MethodPost, path: "/graphql", endpoint: endpoint, body: payload, raw: &body, operation: "github.GraphQLRead"}
	default:
		return &InvalidInputError{Field: "operation", Message: "GraphQL operation " + strconv.Quote(operation) + " has no write policy"}
	}
	if err := g.do(ctx, req); err != nil {
		return err
	}
	if len(body) == 0 {
		return &IncompleteResponseError{Op: req.operation, Missing: "GraphQL answer"}
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return &IncompleteResponseError{Op: req.operation, Missing: "GraphQL answer it could decode"}
	}
	if len(answer.Errors) > 0 {
		gqlErr := &githubGraphQLError{Operation: req.operation}
		for _, e := range answer.Errors {
			gqlErr.Messages = append(gqlErr.Messages, e.Message)
			if e.Type != "" {
				gqlErr.Types = append(gqlErr.Types, e.Type)
			}
		}
		return gqlErr
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(answer.Data, &fields); err != nil || fields == nil {
		return &IncompleteResponseError{Op: req.operation, Missing: "GraphQL data"}
	}
	if raw, ok := fields[field]; !ok || len(raw) == 0 || string(raw) == "null" {
		return &IncompleteResponseError{Op: req.operation, Missing: "GraphQL data." + field}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(answer.Data, out); err != nil {
		return &IncompleteResponseError{Op: req.operation, Missing: "GraphQL data"}
	}
	return nil
}

// githubArmPull is what ArmMerge and DisarmMerge read of a pull request.
type githubArmPull struct {
	ID               string `json:"id"`
	State            string `json:"state"`
	HeadRefOid       string `json:"headRefOid"`
	BaseRefName      string `json:"baseRefName"`
	AutoMergeRequest *struct {
		EnabledAt   string       `json:"enabledAt"`
		MergeMethod string       `json:"mergeMethod"`
		EnabledBy   *githubActor `json:"enabledBy"`
	} `json:"autoMergeRequest"`
	MergeQueueEntry *struct {
		ID       string       `json:"id"`
		Enqueuer *githubActor `json:"enqueuer"`
	} `json:"mergeQueueEntry"`

	// viewer is the login of the identity the token acts as, read beside
	// the pull request.
	viewer  string
	BaseRef *struct {
		BranchProtectionRule *struct {
			RequiresApprovingReviews     bool `json:"requiresApprovingReviews"`
			RequiredApprovingReviewCount int  `json:"requiredApprovingReviewCount"`
			DismissesStaleReviews        bool `json:"dismissesStaleReviews"`
			RequireLastPushApproval      bool `json:"requireLastPushApproval"`
			IsAdminEnforced              bool `json:"isAdminEnforced"`
			BypassPullRequestAllowances  *struct {
				TotalCount int `json:"totalCount"`
			} `json:"bypassPullRequestAllowances"`
		} `json:"branchProtectionRule"`
		Rules *struct {
			Nodes []struct {
				Type       string `json:"type"`
				Parameters *struct {
					RequiredApprovingReviewCount int  `json:"requiredApprovingReviewCount"`
					DismissStaleReviewsOnPush    bool `json:"dismissStaleReviewsOnPush"`
					RequireLastPushApproval      bool `json:"requireLastPushApproval"`
				} `json:"parameters"`
				RepositoryRuleset *struct {
					Enforcement  string `json:"enforcement"`
					BypassActors *struct {
						TotalCount int `json:"totalCount"`
					} `json:"bypassActors"`
				} `json:"repositoryRuleset"`
			} `json:"nodes"`
		} `json:"rules"`
	} `json:"baseRef"`
}

// withdrawsStaleApproval reports whether the base branch's protection, a
// classic rule or a ruleset, requires an approval and withdraws it when a
// commit is pushed: by dismissing stale reviews or by requiring approval of
// the latest push. Only then does an armed auto-merge wait for a review of
// whatever head it would land.
//
// A rule nobody may bypass is the only guard. A classic rule counts only
// when it is enforced on administrators and grants no pull-request bypass
// allowance; a ruleset rule only when its ruleset is actively enforced (not
// evaluate-only or disabled) and lists no bypass actor. Any actor who may
// bypass the rule, the factory's own identity included, could land a head
// nobody reviewed, so the base then counts as unguarded.
func (p *githubArmPull) withdrawsStaleApproval() bool {
	if p.BaseRef == nil {
		return false
	}
	if r := p.BaseRef.BranchProtectionRule; r != nil && r.RequiresApprovingReviews && r.RequiredApprovingReviewCount > 0 &&
		(r.DismissesStaleReviews || r.RequireLastPushApproval) &&
		r.IsAdminEnforced && r.BypassPullRequestAllowances != nil && r.BypassPullRequestAllowances.TotalCount == 0 {
		return true
	}
	if p.BaseRef.Rules == nil {
		return false
	}
	for _, rule := range p.BaseRef.Rules.Nodes {
		if rule.Type != "PULL_REQUEST" || rule.Parameters == nil {
			continue
		}
		set := rule.RepositoryRuleset
		if set == nil || set.Enforcement != "ACTIVE" || set.BypassActors == nil || set.BypassActors.TotalCount != 0 {
			continue
		}
		if rule.Parameters.RequiredApprovingReviewCount > 0 &&
			(rule.Parameters.DismissStaleReviewsOnPush || rule.Parameters.RequireLastPushApproval) {
			return true
		}
	}
	return false
}

// githubActor is a GraphQL Actor: its concrete type and its login.
type githubActor struct {
	Typename string `json:"__typename"`
	Login    string `json:"login"`
}

// isViewer reports whether actor is the identity the token acts as. GraphQL
// names a GitHub App's bot user without the "[bot]" suffix as an actor and
// with it as the viewer, so the suffix is not compared; the actor's type is,
// so a person whose login is the App's slug is never the App. A viewer
// whose login ends in "[bot]" is matched only by a Bot actor, and any other
// viewer only by a User actor.
func (p *githubArmPull) isViewer(actor *githubActor) bool {
	if actor == nil || actor.Login == "" || p.viewer == "" {
		return false
	}
	viewer := strings.ToLower(p.viewer)
	wantType := "User"
	if strings.HasSuffix(viewer, "[bot]") {
		wantType = "Bot"
	}
	return actor.Typename == wantType &&
		strings.TrimSuffix(strings.ToLower(actor.Login), "[bot]") == strings.TrimSuffix(viewer, "[bot]")
}

// armedBy reports whether the pull request's auto-merge was enabled by the
// token's own identity with the given GraphQL merge method.
func (p *githubArmPull) armedBy(method string) bool {
	a := p.AutoMergeRequest
	return a != nil && a.MergeMethod == method && p.isViewer(a.EnabledBy)
}

const githubArmPullQuery = `query($owner: String!, $name: String!, $number: Int!) {
  viewer { login }
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      id state headRefOid baseRefName
      autoMergeRequest { enabledAt mergeMethod enabledBy { __typename login } }
      mergeQueueEntry { id enqueuer { __typename login } }
      baseRef {
        branchProtectionRule { requiresApprovingReviews requiredApprovingReviewCount dismissesStaleReviews requireLastPushApproval isAdminEnforced bypassPullRequestAllowances(first: 1) { totalCount } }
        rules(first: 100) { nodes { type parameters { ... on PullRequestParameters { requiredApprovingReviewCount dismissStaleReviewsOnPush requireLastPushApproval } } repositoryRuleset { enforcement bypassActors(first: 1) { totalCount } } } }
      }
    }
  }
}`

const githubMergeQueueQuery = `query($owner: String!, $name: String!, $branch: String!) {
  repository(owner: $owner, name: $name) {
    mergeQueue(branch: $branch) { id configuration { mergeMethod } }
  }
}`

const githubEnqueueMutation = `mutation($input: EnqueuePullRequestInput!) {
  enqueuePullRequest(input: $input) { clientMutationId }
}`

const githubEnableAutoMergeMutation = `mutation($input: EnablePullRequestAutoMergeInput!) {
  enablePullRequestAutoMerge(input: $input) { clientMutationId }
}`

const githubDequeueMutation = `mutation($input: DequeuePullRequestInput!) {
  dequeuePullRequest(input: $input) { clientMutationId }
}`

const githubDisableAutoMergeMutation = `mutation($input: DisablePullRequestAutoMergeInput!) {
  disablePullRequestAutoMerge(input: $input) { clientMutationId }
}`

// armPull reads the pull request over GraphQL; a pull request GitHub does
// not report, or reports as a NOT_FOUND error, is NotFoundError.
func (g *GitHubBackend) armPull(ctx context.Context, repo RepoRef, number int) (*githubArmPull, error) {
	var data struct {
		Viewer *struct {
			Login string `json:"login"`
		} `json:"viewer"`
		Repository *struct {
			PullRequest *githubArmPull `json:"pullRequest"`
		} `json:"repository"`
	}
	vars := map[string]any{"owner": repo.Owner, "name": repo.Repo, "number": number}
	if err := g.githubGraphQL(ctx, "github.GraphQLRead", githubArmPullQuery, vars, "repository", &data); err != nil {
		var gqlErr *githubGraphQLError
		if errors.As(err, &gqlErr) && gqlErr.notFound() {
			return nil, &NotFoundError{Entity: "pull request", ID: repo.String() + "#" + strconv.Itoa(number)}
		}
		return nil, err
	}
	if data.Repository == nil || data.Repository.PullRequest == nil || data.Repository.PullRequest.ID == "" {
		return nil, &NotFoundError{Entity: "pull request", ID: repo.String() + "#" + strconv.Itoa(number)}
	}
	pull := data.Repository.PullRequest
	// Ownership of an arming is judged against the viewer and the actor of
	// each arming. An answer without them cannot say whose arming is there,
	// so it is incomplete, never "nothing of ours is armed".
	if data.Viewer == nil || strings.TrimSpace(data.Viewer.Login) == "" {
		return nil, &IncompleteResponseError{Op: "github.GraphQLRead", Missing: "viewer login"}
	}
	pull.viewer = data.Viewer.Login
	if pull.AutoMergeRequest != nil && (pull.AutoMergeRequest.EnabledBy == nil || pull.AutoMergeRequest.EnabledBy.Login == "") {
		return nil, &IncompleteResponseError{Op: "github.GraphQLRead", Missing: "autoMergeRequest.enabledBy"}
	}
	if pull.MergeQueueEntry != nil && (pull.MergeQueueEntry.Enqueuer == nil || pull.MergeQueueEntry.Enqueuer.Login == "") {
		return nil, &IncompleteResponseError{Op: "github.GraphQLRead", Missing: "mergeQueueEntry.enqueuer"}
	}
	return pull, nil
}

// ArmMerge enqueues the pull request where its base has a merge queue and
// enables auto-merge otherwise, both pinned to expectedHead. It never merges
// and never deletes the branch. A queue that would land the pull request by
// another method than spec.Method is refused rather than joined.
func (g *GitHubBackend) ArmMerge(ctx context.Context, repo RepoRef, number int, spec MergeSpec, expectedHead string) error {
	method, ok := githubMergeMethods[strings.ToLower(strings.TrimSpace(spec.Method))]
	if !ok {
		return &ForgeUnsupportedError{Type: ForgeGitHub, Capability: "merge method " + spec.Method}
	}
	if expectedHead == "" {
		return &InvalidInputError{
			Field:   "expected_head",
			Message: "arming a merge must name the tree that was approved, or a later commit lands on an older review",
		}
	}
	subject := repo.String() + "#" + strconv.Itoa(number)
	pull, err := g.armPull(ctx, repo, number)
	if err != nil {
		return err
	}
	switch pull.State {
	case "MERGED":
		return nil
	case "CLOSED":
		return &InvalidInputError{Field: "number", Message: subject + " is closed; a closed pull request is not armed"}
	}
	if pull.HeadRefOid != expectedHead {
		return &HeadMovedError{Subject: subject, Reviewed: shortSHA(expectedHead), Current: shortSHA(pull.HeadRefOid)}
	}
	if !pull.withdrawsStaleApproval() {
		return staleApprovalUnguarded(ForgeGitHub, pull.BaseRefName)
	}

	var queue struct {
		Repository *struct {
			MergeQueue *struct {
				ID            string `json:"id"`
				Configuration *struct {
					MergeMethod string `json:"mergeMethod"`
				} `json:"configuration"`
			} `json:"mergeQueue"`
		} `json:"repository"`
	}
	vars := map[string]any{"owner": repo.Owner, "name": repo.Repo, "branch": pull.BaseRefName}
	if err := g.githubGraphQL(ctx, "github.GraphQLRead", githubMergeQueueQuery, vars, "repository", &queue); err != nil {
		return err
	}
	graphMethod := strings.ToUpper(method)

	var mutation, field string
	var queued bool
	var input map[string]any
	if queue.Repository != nil && queue.Repository.MergeQueue != nil {
		mq := queue.Repository.MergeQueue
		if mq.Configuration != nil && mq.Configuration.MergeMethod != "" && mq.Configuration.MergeMethod != graphMethod {
			return &ForgeUnsupportedError{
				Type:       ForgeGitHub,
				Capability: "merge method " + spec.Method + " on a merge queue that merges by " + strings.ToLower(mq.Configuration.MergeMethod),
			}
		}
		if pull.MergeQueueEntry != nil {
			// An entry this identity queued is this arming: the head is
			// still the reviewed one, and GitHub drops an entry whose head
			// moves. One someone else queued is theirs: it is not counted as
			// armed, so it is never later dequeued as the factory's.
			if pull.isViewer(pull.MergeQueueEntry.Enqueuer) {
				return nil
			}
			return &ForgeUnsupportedError{
				Type:       ForgeGitHub,
				Capability: "arming " + subject + ", whose merge queue entry another actor holds",
			}
		}
		mutation, field, queued = githubEnqueueMutation, "enqueuePullRequest", true
		input = map[string]any{"pullRequestId": pull.ID, "expectedHeadOid": expectedHead}
	} else {
		if pull.AutoMergeRequest != nil {
			// GitHub refuses a second enable. An auto-merge this identity
			// enabled by this method was pinned to the head it then had;
			// the head is still the reviewed one and the base withdraws a
			// stale approval, so it is this arming. One someone else
			// enabled, or by another method, is theirs: it is not taken
			// over, disabled or counted as armed.
			if pull.armedBy(graphMethod) {
				return nil
			}
			return &ForgeUnsupportedError{
				Type:       ForgeGitHub,
				Capability: "arming " + subject + ", whose auto-merge another actor or merge method already holds",
			}
		}
		mutation, field = githubEnableAutoMergeMutation, "enablePullRequestAutoMerge"
		input = map[string]any{"pullRequestId": pull.ID, "expectedHeadOid": expectedHead, "mergeMethod": graphMethod}
		if spec.CommitTitle != "" {
			input["commitHeadline"] = spec.CommitTitle
		}
		if spec.CommitMessage != "" {
			input["commitBody"] = spec.CommitMessage
		}
	}
	err = g.githubGraphQL(ctx, "ArmMerge", mutation, map[string]any{"input": input}, field, nil)
	if githubWriteUncertain(err) {
		// Armed only if the pull request now reads as this identity's
		// arming; otherwise the caller records nothing.
		return g.reconcileUncertainWrite(ctx, repo, number, err, func(p *githubArmPull) bool {
			if queued {
				return p.MergeQueueEntry != nil && p.isViewer(p.MergeQueueEntry.Enqueuer)
			}
			return p.HeadRefOid == expectedHead && p.armedBy(graphMethod)
		})
	}
	var gqlErr *githubGraphQLError
	if errors.As(err, &gqlErr) {
		// GitHub refuses a pinned mutation whose head has moved; say so when
		// the head did move, and otherwise report GitHub's own words.
		if current, rerr := g.GetPullRequest(ctx, repo, number); rerr == nil && current.HeadSHA != expectedHead {
			return &HeadMovedError{Subject: subject, Reviewed: shortSHA(expectedHead), Current: shortSHA(current.HeadSHA)}
		}
	}
	return err
}

// DisarmMerge dequeues the pull request or disables its auto-merge, where
// this identity armed it. A merge queue entry or auto-merge another actor
// holds is theirs and is left alone, so a stale factory record never
// cancels a maintainer's arming; with nothing of the factory's left, a
// second call is a no-op. Each one is read again just before it is
// cancelled, and a cancel GitHub did not confirm is reconciled by reading
// the pull request again.
func (g *GitHubBackend) DisarmMerge(ctx context.Context, repo RepoRef, number int) error {
	pull, err := g.armPull(ctx, repo, number)
	if err != nil {
		return err
	}
	queuedByViewer := func(p *githubArmPull) bool {
		return p.MergeQueueEntry != nil && p.isViewer(p.MergeQueueEntry.Enqueuer)
	}
	autoMergeByViewer := func(p *githubArmPull) bool {
		return p.AutoMergeRequest != nil && p.isViewer(p.AutoMergeRequest.EnabledBy)
	}
	if queuedByViewer(pull) {
		vars := map[string]any{"input": map[string]any{"id": pull.ID}}
		err := g.githubGraphQL(ctx, "DisarmMerge", githubDequeueMutation, vars, "dequeuePullRequest", nil)
		if githubWriteUncertain(err) {
			err = g.reconcileUncertainWrite(ctx, repo, number, err, func(p *githubArmPull) bool { return !queuedByViewer(p) })
		}
		if err != nil {
			return err
		}
	}
	if autoMergeByViewer(pull) {
		vars := map[string]any{"input": map[string]any{"pullRequestId": pull.ID}}
		err := g.githubGraphQL(ctx, "DisarmMerge", githubDisableAutoMergeMutation, vars, "disablePullRequestAutoMerge", nil)
		if githubWriteUncertain(err) {
			err = g.reconcileUncertainWrite(ctx, repo, number, err, func(p *githubArmPull) bool { return !autoMergeByViewer(p) })
		}
		return err
	}
	return nil
}

// githubWriteUncertain reports a mutation whose outcome is unknown: GitHub
// did not answer it, or answered without the field that confirms it.
func githubWriteUncertain(err error) bool {
	return errors.Is(err, ErrForgeWriteUnconfirmed) || errors.Is(err, ErrIncompleteResponse)
}

// reconcileUncertainWrite reads the pull request again after a mutation
// whose outcome is unknown: nil when it reads as done, and otherwise the
// mutation's error, joined with the read's when the read failed too.
func (g *GitHubBackend) reconcileUncertainWrite(ctx context.Context, repo RepoRef, number int, writeErr error, done func(*githubArmPull) bool) error {
	pull, err := g.armPull(ctx, repo, number)
	if err != nil {
		return errors.Join(writeErr, fmt.Errorf("sdlc: github reconcile %s#%d: %w", repo.String(), number, err))
	}
	if done(pull) {
		return nil
	}
	return writeErr
}

// githubMaxPullFiles is the most files GitHub's pull request files listing
// returns, however many the change touches.
const githubMaxPullFiles = 3000

type githubChangedFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
	Status           string `json:"status"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
}

// ListPullRequestFiles returns every file the pull request changes, paged to
// the end; a listing that never ends is a fault.
func (g *GitHubBackend) ListPullRequestFiles(ctx context.Context, repo RepoRef, number int) ([]ForgeChangedFile, error) {
	var files []ForgeChangedFile
	err := forgePages(ctx, &g.forgeHTTP, forgeListing{
		operation: "ListPullRequestFiles",
		path:      pullPath(repo, number) + "/files",
		maxPages:  maxIssuePages,
		exhausted: backendError("ListPullRequestFiles", errPullFilePagesExhausted),
	}, func(page []githubChangedFile) bool {
		for _, f := range page {
			files = append(files, ForgeChangedFile{
				Path:         f.Filename,
				PreviousPath: f.PreviousFilename,
				Status:       strings.ToLower(f.Status),
				Additions:    f.Additions,
				Deletions:    f.Deletions,
			})
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	// GitHub stops the listing at its cap without saying so: a listing that
	// reaches it may be missing files.
	if len(files) >= githubMaxPullFiles {
		return nil, &ChangedFilesTruncatedError{
			Type:    ForgeGitHub,
			Subject: repo.String() + "#" + strconv.Itoa(number),
			Listed:  len(files),
		}
	}
	return files, nil
}
