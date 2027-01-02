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

// Package sdlc is the SDK client for the SDLC module of the Software
// Factory: binding a forge repository to an orchestration Project and
// reading what a Task's attempt delivered. Tasks, Jobs and Sessions
// themselves are the orchestrator client's; the module's records only
// reference them.
package sdlc

import (
	"context"
	"fmt"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/agents"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// serviceName is the transport service the SDLC verbs route under.
const serviceName = "quicbaas.SDLC"

// Client is the SDLC module's SDK surface.
type Client interface {
	// Bind attaches a forge binding to a project, replacing any earlier one.
	Bind(ctx context.Context, req *BindRequest) (*ProjectBinding, error)

	// Unbind detaches the project's binding.
	Unbind(ctx context.Context, tenantID, projectID string) error

	// Binding returns the project's binding.
	Binding(ctx context.Context, tenantID, projectID string) (*ProjectBinding, error)

	// Delivery returns what the task's attempt published.
	Delivery(ctx context.Context, tenantID, taskID string) (*Delivery, error)

	// ListForges returns the forge adapters this build carries, so a caller
	// can show an unavailable platform disabled with the reason rather than
	// hide it. Build capability, not tenant data: no tenant is derived.
	ListForges(ctx context.Context) (*ListForgesResponse, error)

	// Onboard provisions the bound repository's forge configuration — its
	// webhook and its label vocabulary — and returns what it did together
	// with the conformance that follows.
	//
	// IDEMPOTENT, so onboarding a fleet is a loop nobody has to keep notes
	// about: a repository already in the desired state is left alone, and one
	// whose webhook was deleted by hand gets it back. This is also the
	// EXPLICIT REPAIR for a conformance finding — Conformance never repairs.
	Onboard(ctx context.Context, tenantID, projectID string) (*OnboardingReport, error)

	// OnboardRepo onboards a forge repository like an existing bound
	// project: it creates the project and the webhook secret, binds the
	// repository and provisions its forge, and reports every step as
	// created, unchanged or a finding. IDEMPOTENT: a second run reports
	// every step unchanged. What it may not do itself — a missing forge
	// token or signing key, an unprotected branch, a stale workflow — it
	// reports as a finding with its remedy.
	OnboardRepo(ctx context.Context, req *RepoOnboardRequest) (*RepoOnboardingReport, error)

	// Conformance reports whether the project is correctly onboarded, and
	// what is wrong if it is not. It changes nothing.
	Conformance(ctx context.Context, tenantID, projectID string) (*ConformanceReport, error)

	// OpenWork reads a bound project's open work from its forge: the open
	// pull requests the project's agent opened, each with its CI and review
	// state, and the open issues carrying a label the factory writes. It
	// changes nothing.
	OpenWork(ctx context.Context, tenantID, projectID string) (*OpenWork, error)

	// Reviewer reports which reviewer profile reviews one pull request: the
	// operator's override when one is recorded, the binding's default
	// otherwise. It changes nothing.
	Reviewer(ctx context.Context, tenantID, projectID string, pullRequest int) (*ReviewerSelection, error)

	// SetReviewer records that one pull request is reviewed by a named
	// profile of the project's binding, and returns the selection that now
	// holds. An operator verb gated like Bind: nothing a forge sends can set
	// one.
	SetReviewer(ctx context.Context, req *SetReviewerRequest) (*ReviewerSelection, error)

	// ClearReviewer removes one pull request's override, so the binding's
	// default reviews it again, and returns the selection that now holds.
	ClearReviewer(ctx context.Context, tenantID, projectID string, pullRequest int) (*ReviewerSelection, error)

	// FileIssue files an issue on a bound project's repository through the
	// binding's own forge token and returns it as the forge stored it. An
	// audited operator verb gated sdlc:issue_create.
	FileIssue(ctx context.Context, req *FileIssueRequest) (*ForgeIssue, error)

	// Collaborators lists the accounts that may rule on a bound project's
	// repository: its owner first, then every collaborator. Read-only.
	Collaborators(ctx context.Context, tenantID, projectID string) (*CollaboratorsResponse, error)

	// AdoptIssue hands one forge issue back to the factory: its task is
	// created — on the named pull request's own head branch when one is
	// named — its holds come off, the trigger label goes on and the ruling
	// is posted. Refused while a live task still holds the issue.
	AdoptIssue(ctx context.Context, req *AdoptIssueRequest) (*Adoption, error)

	// WorkerImageStatus reports the Software Factory worker image refresh on
	// the node: whether its loop serves, whether a pass is running or queued,
	// and what the last pass did. A host verb: no tenant, and the caller needs
	// the cross-tenant worker_images:read.
	WorkerImageStatus(ctx context.Context) (*WorkerImageStatus, error)

	// RefreshWorkerImage queues a full refresh pass and returns at once with
	// the status it left behind; poll WorkerImageStatus for the outcome. The
	// caller needs the cross-tenant worker_images:refresh.
	RefreshWorkerImage(ctx context.Context) (*WorkerImageStatus, error)
}

// ForgeConfig names the repository a project delivers to.
type ForgeConfig struct {
	Type             string            `json:"type" yaml:"type"`
	BaseURL          string            `json:"base_url" yaml:"base_url"`
	Owner            string            `json:"owner" yaml:"owner"`
	Repo             string            `json:"repo" yaml:"repo"`
	Labels           map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
	TriggerLabel     string            `json:"trigger_label" yaml:"trigger_label"`
	WebhookSecretRef string            `json:"webhook_secret_ref,omitempty" yaml:"webhook_secret_ref,omitempty"`
	TokenSecretRef   string            `json:"token_secret_ref,omitempty" yaml:"token_secret_ref,omitempty"`

	// SSHHostKey pins the forge's SSH host public key: one OpenSSH
	// public-key line, required when the project is cloned over ssh so the
	// worker's checkout verifies the forge instead of learning it.
	SSHHostKey string `json:"ssh_host_key,omitempty" yaml:"ssh_host_key,omitempty"`
}

// ReviewPolicy decides when a pull request may land.
type ReviewPolicy struct {
	RequiredApprovals          int               `json:"required_approvals" yaml:"required_approvals"`
	RequireIndependentReviewer bool              `json:"require_independent_reviewer" yaml:"require_independent_reviewer"`
	RequireGreenChecks         bool              `json:"require_green_checks" yaml:"require_green_checks"`
	ChecksSettleWindow         time.Duration     `json:"checks_settle_window,omitempty" yaml:"checks_settle_window,omitempty"`
	Reviewers                  map[string]string `json:"reviewers,omitempty" yaml:"reviewers,omitempty"`
}

// ReviewerConfig is one review seat: the tenant Agent that reviews this
// project's pull requests, and the forge identity it reviews as.
//
// AN EMPTY AGENT MEANS THE PROJECT IS NOT SELF-REVIEWED, which is a
// legitimate configuration rather than a half-finished one: a project reviewed
// by people, or by automation outside this module, binds no reviewer and the
// review runner is never dispatched for it.
//
// IT IS PART OF THE BINDING BECAUSE A BIND REPLACES THE WHOLE RECORD. A client
// that cannot carry this field cannot configure a reviewer, cannot show an
// operator that one is missing, and — worse — erases one that was already set
// the next time the project is bound through it.
type ReviewerConfig struct {
	// Name identifies the profile: what a per-pull-request override names.
	// Optional on the default reviewer, where empty reads as "default";
	// required on every alternate in ProjectBinding.Reviewers.
	Name string `json:"name,omitempty" yaml:"name,omitempty"`

	// CountsTowardMerge says whether the profile's verdicts decide whether a
	// change may land. Unset means true on the default reviewer and false on
	// an alternate; an advisory profile's verdict is shown and never counted.
	CountsTowardMerge *bool `json:"counts_toward_merge,omitempty" yaml:"counts_toward_merge,omitempty"`

	// Agent is the ID of the tenant Agent the seat reviews as. It supplies
	// the backend, model, image and reasoning effort, and must declare the
	// review role. A seat names an Agent, never a pool: seat order is the
	// failover chain.
	Agent string `json:"agent_id,omitempty" yaml:"agent_id,omitempty"`

	// Login is the forge account the reviewer's token authenticates as.
	// Required when an agent is named: it is how the runner recognises its
	// own standing verdicts, and how the independence rule is decided.
	Login string `json:"login,omitempty" yaml:"login,omitempty"`

	// TokenSecretRef names the tenant secret holding the REVIEWER's forge
	// token — deliberately separate from ForgeConfig.TokenSecretRef, which
	// is the account the worker commits as. A verdict posted with the
	// author's own token is a change approving itself.
	TokenSecretRef string `json:"token_secret_ref,omitempty" yaml:"token_secret_ref,omitempty"`

	// StatusContext is the commit status the verdict is published under.
	// Empty takes the module default for the profile's role: the required
	// review context for a profile that counts, and its own
	// "quicbaas/review/<name>" for an advisory one.
	StatusContext string `json:"status_context,omitempty" yaml:"status_context,omitempty"`

	// Endpoint is the root of the model server an opencode reviewer on a
	// local model (ollama/<name>) is served from, as its container reaches
	// it. Required when the seat's Agent is such a reviewer and refused
	// otherwise.
	Endpoint string `json:"endpoint,omitempty" yaml:"endpoint,omitempty"`

	// HostAffinity pins the reviewer session to one fleet node, strictly: an
	// offline node refuses the review rather than running it elsewhere.
	HostAffinity string `json:"host_affinity,omitempty" yaml:"host_affinity,omitempty"`

	// PromptAppend is run-time prompt material appended after the reviewer
	// charter for every review this seat runs. At most 64 KiB.
	PromptAppend string `json:"prompt_append,omitempty" yaml:"prompt_append,omitempty"`
}

// ReviewerSelection is which reviewer profile reviews one pull request, and
// whether an operator chose it.
type ReviewerSelection struct {
	ProjectID   string `json:"project_id" yaml:"project_id"`
	PullRequest int    `json:"pull_request" yaml:"pull_request"`

	// Profile is the profile a review of this pull request runs as.
	Profile string `json:"profile" yaml:"profile"`

	// Overridden reports that an operator chose Profile; false is the
	// binding's default.
	Overridden bool `json:"overridden" yaml:"overridden"`

	// CountsTowardMerge is false for an advisory review.
	CountsTowardMerge bool `json:"counts_toward_merge" yaml:"counts_toward_merge"`

	// StatusContext is the commit status Profile publishes under.
	StatusContext string `json:"status_context" yaml:"status_context"`

	// UpdatedAt is when the override was last written; zero with none.
	UpdatedAt time.Time `json:"updated_at,omitempty" yaml:"updated_at,omitempty"`

	// Redispatched reports that setting the override started a review by the
	// chosen seat now. False while a review already runs: switching reviewer
	// cancels nothing, and the next dispatch is by the chosen seat. Set only
	// on the answer to SetReviewer.
	Redispatched bool `json:"redispatched,omitempty" yaml:"redispatched,omitempty"`
}

// ReviewerRequest names one pull request of one project.
type ReviewerRequest struct {
	TenantID    string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`
	ProjectID   string `json:"project_id" yaml:"project_id"`
	PullRequest int    `json:"pull_request" yaml:"pull_request"`
}

// SetReviewerRequest chooses the reviewer profile for one pull request.
type SetReviewerRequest struct {
	TenantID    string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`
	ProjectID   string `json:"project_id" yaml:"project_id"`
	PullRequest int    `json:"pull_request" yaml:"pull_request"`

	// Profile names one of the binding's reviewer profiles.
	Profile string `json:"profile" yaml:"profile"`
}

// AdoptIssueRequest names the issue an operator adopts.
type AdoptIssueRequest struct {
	TenantID  string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`
	ProjectID string `json:"project_id" yaml:"project_id"`

	// Issue is the issue number on the project's repository.
	Issue int `json:"issue" yaml:"issue"`

	// PullRequest, when set, is the open pull request the task resumes.
	PullRequest int `json:"pull_request,omitempty" yaml:"pull_request,omitempty"`

	// Ruling, when set, is appended to the task's contract and posted on the
	// issue.
	Ruling string `json:"ruling,omitempty" yaml:"ruling,omitempty"`
}

// Adoption is what an adoption did.
type Adoption struct {
	// TaskID is the task created for the issue.
	TaskID string `json:"task_id" yaml:"task_id"`

	// Issue is the adopted issue.
	Issue int `json:"issue" yaml:"issue"`

	// PullRequest is the pull request the task resumes, zero for none.
	PullRequest int `json:"pull_request,omitempty" yaml:"pull_request,omitempty"`

	// Branch is the pull request's head branch the delivery works on.
	Branch string `json:"branch,omitempty" yaml:"branch,omitempty"`

	// Superseded is the finished task that held the issue before, if any.
	Superseded string `json:"superseded,omitempty" yaml:"superseded,omitempty"`
}

// RankingPolicy is a project's contribution to task ordering.
type RankingPolicy struct {
	DefaultPriority    int      `json:"default_priority,omitempty" yaml:"default_priority,omitempty"`
	AnalyzerName       string   `json:"analyzer_name,omitempty" yaml:"analyzer_name,omitempty"`
	DeclaredDependents []string `json:"declared_dependents,omitempty" yaml:"declared_dependents,omitempty"`
}

// ProjectBinding attaches a forge repository and its delivery policy to an
// orchestration Project.
type ProjectBinding struct {
	ProjectID string      `json:"project_id" yaml:"project_id"`
	Forge     ForgeConfig `json:"forge" yaml:"forge"`

	// Strategy names the registered SDLC the project follows.
	Strategy string `json:"strategy" yaml:"strategy"`

	// Worker is the Agent or pool that writes the code.
	Worker agents.AgentRef `json:"worker" yaml:"worker"`

	// Verification are the commands that must pass before review, in order.
	Verification []string `json:"verification,omitempty" yaml:"verification,omitempty"`

	Review ReviewPolicy `json:"review" yaml:"review"`

	// Reviewer is the agent that reviews this project's pull requests.
	// Empty means the project is not self-reviewed.
	Reviewer ReviewerConfig `json:"reviewer,omitempty" yaml:"reviewer,omitempty"`

	// Reviewers are the alternate reviewer profiles, chosen per pull request
	// by an operator's override. Reviewer stays the default. Carried for the
	// same reason Reviewer is: a bind replaces the whole record, so a client
	// that dropped this would erase every alternate on a rebind.
	Reviewers []ReviewerConfig `json:"reviewers,omitempty" yaml:"reviewers,omitempty"`

	// Discovery selects which discovery paths this project runs:
	// "both" (default), "poll" or "webhook".
	Discovery string `json:"discovery,omitempty" yaml:"discovery,omitempty"`

	// TriageMayClose lets triage close an issue it found is already done.
	// Off by default: closing carries weight a label does not.
	TriageMayClose bool `json:"triage_may_close,omitempty" yaml:"triage_may_close,omitempty"`

	// Triage is the Agent or pool that triages this project's open issues.
	// Empty takes the node's default triage agent, then Worker. Triage reads
	// and judges and writes no code, so a project can point it at a cheaper
	// or locally hosted model.
	Triage agents.AgentRef `json:"triage,omitempty" yaml:"triage,omitempty"`

	// WorkerPromptAppend and TriagePromptAppend are run-time prompt material
	// appended after the worker's and triage's charters for every session of
	// that slot. At most 64 KiB each.
	WorkerPromptAppend string `json:"worker_prompt_append,omitempty" yaml:"worker_prompt_append,omitempty"`
	TriagePromptAppend string `json:"triage_prompt_append,omitempty" yaml:"triage_prompt_append,omitempty"`

	// MaxReviewRounds bounds the review rounds; zero takes the default.
	MaxReviewRounds int `json:"max_review_rounds,omitempty" yaml:"max_review_rounds,omitempty"`

	Ranking RankingPolicy `json:"ranking" yaml:"ranking"`

	// Onboarding declares what provisioning writes to the forge and what
	// conformance checks. Every field defaults, so a binding that says
	// nothing about onboarding still onboards correctly — which is what
	// makes twenty-eight repositories twenty-eight rows rather than
	// twenty-eight decisions.
	Onboarding OnboardingConfig `json:"onboarding,omitempty" yaml:"onboarding,omitempty"`

	// Clustering decides whether triage adopts related ready issues as one
	// task and one pull request. The zero value is ON with the default size.
	Clustering ClusteringPolicy `json:"clustering,omitempty" yaml:"clustering,omitempty"`

	// Rulers are forge logins, beyond the repository's owner and the node's
	// configured rulers, whose comment on a parked issue is an owner ruling.
	// Each must be the owner or a collaborator of the repository; see
	// Collaborators. Carried for the reason Reviewers is: a bind replaces the
	// whole record.
	Rulers []string `json:"rulers,omitempty" yaml:"rulers,omitempty"`

	// Profile is the SDLC profile the binding is held to: empty for the
	// standard profile, or "ai-native". Carried for the reason Reviewers is:
	// a bind replaces the whole record.
	Profile string `json:"profile,omitempty" yaml:"profile,omitempty"`

	// OpenPRCap is the largest number of open, non-draft pull requests the
	// repository may hold (SF-TR-01). Required and positive: the server
	// refuses a bind without it, because the cap has no default.
	OpenPRCap int `json:"open_pr_cap" yaml:"open_pr_cap"`

	// Hooks are the settings of the project's worker hooks. The server
	// enforces them before review. Carried for the reason Reviewers is: a
	// bind replaces the whole record, so a bind without hooks clears them.
	Hooks HookConfig `json:"hooks,omitempty" yaml:"hooks,omitempty"`

	// Autonomy is how far the pipeline takes a delivery without a person:
	// "review" stops at the reviewed pull request, "merge" merges it, and
	// "production" merges it and then waits for a ruler to authorize the
	// merged commit. Empty merges, as before the tiers. The server refuses any
	// other value. Carried for the reason Reviewers is: a bind replaces the
	// whole record.
	Autonomy string `json:"autonomy,omitempty" yaml:"autonomy,omitempty"`

	// Telemetry is where the project's agent sessions export their metrics and
	// events. Carried for the reason Reviewers is: a bind replaces the whole
	// record, so a bind without it stops the export.
	Telemetry SessionTelemetryPolicy `json:"telemetry,omitzero" yaml:"telemetry,omitempty"`

	// ManagedSettings are the deny rules the project's agent sessions run
	// under. Carried for the reason Reviewers is: a bind replaces the whole
	// record, so a bind without them clears them.
	ManagedSettings ManagedSettingsPolicy `json:"managed_settings,omitzero" yaml:"managed_settings,omitempty"`

	// SecurityScan is the project's weekly security scan issue. Carried for
	// the reason Reviewers is: a bind replaces the whole record.
	SecurityScan SecurityScanPolicy `json:"security_scan,omitzero" yaml:"security_scan,omitempty"`

	CreatedAt time.Time `json:"created_at,omitempty" yaml:"created_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty" yaml:"updated_at,omitempty"`
}

// SessionTelemetryPolicy says where a project's agent sessions export their
// OpenTelemetry metrics and events. The zero value exports nothing.
type SessionTelemetryPolicy struct {
	// Endpoint is the OTLP collector's base URL. The server takes https only,
	// without credentials, a query or a fragment.
	Endpoint string `json:"endpoint,omitempty" yaml:"endpoint,omitempty"`

	// Protocol is "grpc", "http/protobuf" or "http/json"; empty takes
	// "http/protobuf".
	Protocol string `json:"protocol,omitempty" yaml:"protocol,omitempty"`
}

// ManagedSettingsPolicy is what a project's agent sessions are never allowed
// to do. The zero value adds no rule.
type ManagedSettingsPolicy struct {
	// Deny are Claude Code permission rules, "Tool" or "Tool(specifier)". The
	// server refuses rules that together are too long to start a session with.
	Deny []string `json:"deny,omitempty" yaml:"deny,omitempty"`
}

// SecurityScanPolicy says whether a project's repository gets a weekly
// security scan issue. The zero value files none.
type SecurityScanPolicy struct {
	// Weekly files the week's scan issue once per ISO week (UTC).
	Weekly bool `json:"weekly,omitempty" yaml:"weekly,omitempty"`

	// Labels are put on the scan issue; each must exist in the repository.
	Labels []string `json:"labels,omitempty" yaml:"labels,omitempty"`
}

// ClusteringPolicy is a project's issue clustering: related ready issues are
// adopted as one task and one pull request.
type ClusteringPolicy struct {
	// Disabled makes every ready issue its own task.
	Disabled bool `json:"disabled,omitempty" yaml:"disabled,omitempty"`

	// MaxSize bounds how many issues one task covers, the anchor included;
	// zero takes the module's default.
	MaxSize int `json:"max_size,omitempty" yaml:"max_size,omitempty"`
}

// HookConfig is what a project's worker hooks need to know about it. Every
// field is optional; the conformance report of an ai-native binding names each
// one that is unset. The server enforces them before review: work that is not
// formatted, fails lint, or changes a test a bug fix must keep is sent back.
type HookConfig struct {
	// Format is the project's format commands, in order. The server refuses a
	// blank entry.
	Format []string `json:"format,omitempty" yaml:"format,omitempty"`

	// Lint is the project's lint commands, in order. The server refuses a
	// blank entry.
	Lint []string `json:"lint,omitempty" yaml:"lint,omitempty"`

	// BugLabels are the forge labels that mark an issue as a bug.
	BugLabels []string `json:"bug_labels,omitempty" yaml:"bug_labels,omitempty"`

	// TestPaths are the paths of the repository that hold its tests.
	TestPaths []string `json:"test_paths,omitempty" yaml:"test_paths,omitempty"`
}

// OnboardingConfig declares what provisioning writes to the forge and what
// conformance checks for one bound repository.
type OnboardingConfig struct {
	// WebhookEvents are the forge events the delivery subscribes to. Empty
	// takes the module's defaults.
	WebhookEvents []string `json:"webhook_events,omitempty" yaml:"webhook_events,omitempty"`

	// ProtectedBranch is the branch whose protection conformance reads.
	ProtectedBranch string `json:"protected_branch,omitempty" yaml:"protected_branch,omitempty"`

	// RequiredStatusContexts are the commit-status contexts that branch's
	// protection must require, so a change cannot land past a gate quicbaas
	// is the only writer of.
	RequiredStatusContexts []string `json:"required_status_contexts,omitempty" yaml:"required_status_contexts,omitempty"`

	// ForbiddenPaths are repository paths that must NOT exist — the drift
	// check for the orchestration workflows the cutover deleted.
	ForbiddenPaths []string `json:"forbidden_paths,omitempty" yaml:"forbidden_paths,omitempty"`

	// ForbiddenPathsRef is the ref that check reads; empty reads the
	// default branch.
	ForbiddenPathsRef string `json:"forbidden_paths_ref,omitempty" yaml:"forbidden_paths_ref,omitempty"`

	// LabelColors overrides the fill a label is CREATED with, keyed by the
	// module's label key. An existing label's colour is never changed.
	LabelColors map[string]string `json:"label_colors,omitempty" yaml:"label_colors,omitempty"`
}

// PullRequest is the pull request an attempt opened.
type PullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url,omitempty"`
	State  string `json:"state"`
	Title  string `json:"title,omitempty"`
	Base   string `json:"base,omitempty"`
}

// ReviewRecord is one reviewer's verdict on one head.
type ReviewRecord struct {
	Reviewer    string    `json:"reviewer"`
	ModelFamily string    `json:"model_family,omitempty"`
	Verdict     string    `json:"verdict"`
	HeadSHA     string    `json:"head_sha"`
	ExternalID  string    `json:"external_id,omitempty"`
	Round       int       `json:"round"`
	Findings    string    `json:"findings,omitempty"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// CheckRecord is the latest state of one check context on one head.
type CheckRecord struct {
	Name       string    `json:"name"`
	HeadSHA    string    `json:"head_sha"`
	Status     string    `json:"status"`
	ForgeRunID string    `json:"forge_run_id,omitempty"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
}

// SupersessionRecord is one CI run the delivery's head moved past.
//
// Head pinning already stops the engine ACTING on a displaced result, so a
// superseded run is waste rather than incorrectness. It is still VISIBLE on the
// forge, though, and on a platform that keys a re-run to the workflow rather
// than to the commit — Gitea does — re-running it cancels the run on the real
// head. This record is how a caller tells a live run from an obsolete one
// before touching it.
type SupersessionRecord struct {
	// Name is the check context the run reported under and ForgeRunID the id
	// that addresses it on the forge.
	Name       string `json:"name"`
	ForgeRunID string `json:"forge_run_id,omitempty"`

	// HeadSHA is the head the run was started for, SupersededBy the head that
	// displaced it. The pair is the whole fact: a run on a head is not stale, a
	// run on a head something else replaced is.
	HeadSHA      string `json:"head_sha"`
	SupersededBy string `json:"superseded_by"`

	// Status is what the run was doing when it was displaced.
	Status string `json:"status"`

	// Disposition is "finished" (already complete, holds nothing), "cancelled"
	// (the forge stopped it) or "orphaned" (still in flight and nothing will
	// stop it).
	Disposition string `json:"disposition"`

	// Detail says why the disposition is what it is, for an orphan especially.
	Detail string `json:"detail,omitempty"`

	ObservedAt time.Time `json:"observed_at"`
}

// Delivery records the git side of one attempt at a Task.
type Delivery struct {
	TaskID    string `json:"task_id"`
	ProjectID string `json:"project_id"`
	Attempt   int    `json:"attempt"`
	Branch    string `json:"branch"`
	Base      string `json:"base"`
	Target    string `json:"target"`

	// RequiresPullRequest records the branch plan's review decision.
	RequiresPullRequest bool `json:"requires_pull_request"`

	// DeleteAfterMerge records whether the branch goes once it has landed.
	DeleteAfterMerge bool `json:"delete_after_merge,omitempty"`

	HeadSHA     string         `json:"head_sha,omitempty"`
	WorkDir     string         `json:"work_dir,omitempty"`
	PullRequest PullRequest    `json:"pull_request"`
	Reviews     []ReviewRecord `json:"reviews,omitempty"`
	Checks      []CheckRecord  `json:"checks,omitempty"`

	// SupersededRuns are the CI runs a moved head left behind. Checks holds the
	// latest head only, so this is the only record that a run on an earlier head
	// exists and must not be re-run.
	SupersededRuns []SupersessionRecord `json:"superseded_runs,omitempty"`

	// ReviewRoundBonus is how many review rounds this task has beyond the
	// project's, granted one at a time from the attention inbox.
	ReviewRoundBonus int `json:"review_round_bonus,omitempty"`

	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// BindRequest attaches a binding to a project.
type BindRequest struct {
	TenantID  string         `json:"tenant_id,omitempty"`
	ProjectID string         `json:"project_id"`
	Binding   ProjectBinding `json:"binding"`
	// Paused binds without switching the project's autonomy on, so it can be
	// staged before the poller adopts its issues. It never turns autonomy off.
	Paused bool `json:"paused,omitempty"`
}

// UnbindRequest detaches a project's binding.
type UnbindRequest struct {
	TenantID  string `json:"tenant_id,omitempty"`
	ProjectID string `json:"project_id"`
}

// UnbindResponse acknowledges an unbind.
type UnbindResponse struct {
	Unbound bool `json:"unbound"`
}

// GetBindingRequest reads a project's binding.
type GetBindingRequest struct {
	TenantID  string `json:"tenant_id,omitempty"`
	ProjectID string `json:"project_id"`
}

// ListForgesRequest reads the build's registered forge adapters. It carries
// no field: the adapters are the same for every caller on a given build.
type ListForgesRequest struct{}

// ListForgesResponse lists the forge platforms this build can talk to.
type ListForgesResponse struct {
	// Forges are the registered platform types, sorted so two reads
	// serialize identically.
	Forges []string `json:"forges"`

	// Count is len(Forges).
	Count int `json:"count"`
}

// GetDeliveryRequest reads a task's delivery.
type GetDeliveryRequest struct {
	TenantID string `json:"tenant_id,omitempty"`
	TaskID   string `json:"task_id"`
}

// OnboardRequest provisions a bound project's repository.
type OnboardRequest struct {
	TenantID  string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`
	ProjectID string `json:"project_id" yaml:"project_id"`
}

// ConformanceRequest reads a project's onboarding conformance.
type ConformanceRequest struct {
	TenantID  string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`
	ProjectID string `json:"project_id" yaml:"project_id"`
}

// OnboardingReport is what a provisioning pass did, plus the conformance the
// repository is in afterwards.
//
// The two together, because "onboarding succeeded" and "the repository is now
// conformant" are different claims: provisioning can succeed while a stale
// workflow it is not allowed to delete remains.
type OnboardingReport struct {
	ProjectID string `json:"project_id" yaml:"project_id"`
	TenantID  string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`
	Repo      string `json:"repo,omitempty" yaml:"repo,omitempty"`

	// WebhookURL is the delivery this node provisioned, empty for a
	// poll-only project.
	WebhookURL string `json:"webhook_url,omitempty" yaml:"webhook_url,omitempty"`

	// WebhookEnsured reports that the delivery was created or brought into
	// line with the spec.
	WebhookEnsured bool `json:"webhook_ensured" yaml:"webhook_ensured"`

	// LabelsCreated names the labels this pass created, empty on a repeat
	// run. It is the idempotency evidence an operator sees.
	LabelsCreated []string `json:"labels_created,omitempty" yaml:"labels_created,omitempty"`

	// Conformance is the state the repository is in after provisioning.
	Conformance *ConformanceReport `json:"conformance,omitempty" yaml:"conformance,omitempty"`
}

// RepoOnboardRequest onboards one forge repository like an existing, bound
// project.
type RepoOnboardRequest struct {
	TenantID string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`

	// Repo is the repository's name on the template's forge and owner, one
	// path segment.
	Repo string `json:"repo" yaml:"repo"`

	// Like is the ID of the bound project the repository is onboarded like.
	Like string `json:"like" yaml:"like"`

	// MaxConcurrency bounds the new project's concurrent jobs. Zero takes
	// the template's.
	MaxConcurrency int `json:"max_concurrency,omitempty" yaml:"max_concurrency,omitempty"`

	// Paused binds without switching the new project's autonomy on.
	Paused bool `json:"paused,omitempty" yaml:"paused,omitempty"`

	// Preflight runs the verification commands once on the default branch in
	// the worker image and switches autonomy on only when they pass.
	Preflight bool `json:"preflight,omitempty" yaml:"preflight,omitempty"`
}

// What one repository onboarding step did.
const (
	OnboardCreated   = "created"
	OnboardUnchanged = "unchanged"
	OnboardFinding   = "finding"
)

// RepoOnboardStep is one onboarding step's outcome.
type RepoOnboardStep struct {
	Step string `json:"step" yaml:"step"`

	// Outcome is OnboardCreated, OnboardUnchanged or OnboardFinding.
	Outcome string `json:"outcome" yaml:"outcome"`

	// Detail says what the step created, or what it found wrong.
	Detail string `json:"detail,omitempty" yaml:"detail,omitempty"`

	// Remedy says what fixes a finding.
	Remedy string `json:"remedy,omitempty" yaml:"remedy,omitempty"`
}

// RepoOnboardingReport is every step's outcome and the conformance the
// repository is in afterwards.
type RepoOnboardingReport struct {
	TenantID string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`

	// ProjectID is the onboarded project, empty when it could not be
	// created.
	ProjectID string `json:"project_id,omitempty" yaml:"project_id,omitempty"`

	// Repo is the onboarded repository as "owner/repo".
	Repo string `json:"repo" yaml:"repo"`

	// Steps are the steps in the order they ran.
	Steps []RepoOnboardStep `json:"steps" yaml:"steps"`

	// Conformance is the repository's state after onboarding, absent when
	// the project was never bound.
	Conformance *ConformanceReport `json:"conformance,omitempty" yaml:"conformance,omitempty"`
}

// ConformanceFinding is one thing that is wrong, and what to do about it.
//
// EVERY FINDING CARRIES A REMEDY. "Not conformant" is useless, and the
// repairs differ: a missing webhook is an Onboard call, a stale workflow is a
// commit to the repository, a missing protection context is a setting only
// the repository's owner may change.
type ConformanceFinding struct {
	// Class is the failure mode — "webhook_missing", "label_missing",
	// "stale_workflow", "protection_context_missing" and the rest.
	Class string `json:"class" yaml:"class"`

	// Check names the conformance check that produced the finding.
	Check string `json:"check" yaml:"check"`

	// Subject is what the finding is about: the label name, the repository
	// path, the status context, the webhook URL.
	Subject string `json:"subject,omitempty" yaml:"subject,omitempty"`

	// Detail says what was observed.
	Detail string `json:"detail" yaml:"detail"`

	// Remedy says what fixes it.
	Remedy string `json:"remedy" yaml:"remedy"`
}

// ConformanceCheckResult is one check's outcome, so a caller can render
// "webhook ok, labels ok, protection unsupported" rather than only failures.
type ConformanceCheckResult struct {
	Name string `json:"name" yaml:"name"`

	// Status is "pass", "fail", "unsupported", "not_applicable" or "error".
	Status   string `json:"status" yaml:"status"`
	Findings int    `json:"findings" yaml:"findings"`
}

// ConformanceReport answers "is this project correctly onboarded, and if not,
// what is wrong".
type ConformanceReport struct {
	ProjectID string `json:"project_id" yaml:"project_id"`
	TenantID  string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`
	Repo      string `json:"repo,omitempty" yaml:"repo,omitempty"`

	// Conformant is true only when every check that RAN passed. A check that
	// errored makes the report non-conformant; a check the platform does not
	// support, or that the binding does not ask for, does not.
	Conformant bool `json:"conformant" yaml:"conformant"`

	// WebhookURL is where this node expects the repository to deliver.
	WebhookURL string `json:"webhook_url,omitempty" yaml:"webhook_url,omitempty"`

	// Checks is every check and its verdict, in a stable order.
	Checks []ConformanceCheckResult `json:"checks" yaml:"checks"`

	// Findings is everything wrong, in check order.
	Findings []ConformanceFinding `json:"findings,omitempty" yaml:"findings,omitempty"`

	// CheckedAt is when the pass ran.
	CheckedAt time.Time `json:"checked_at" yaml:"checked_at"`
}

// OpenWorkRequest reads a bound project's open work.
type OpenWorkRequest struct {
	TenantID  string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`
	ProjectID string `json:"project_id" yaml:"project_id"`
}

// OpenPullRequest is one open pull request the project's agent opened.
type OpenPullRequest struct {
	Number  int    `json:"number" yaml:"number"`
	Title   string `json:"title" yaml:"title"`
	HeadRef string `json:"head_ref" yaml:"head_ref"`
	HeadSHA string `json:"head_sha" yaml:"head_sha"`

	// CIState is "success", "failure", "pending" or "none".
	CIState string `json:"ci_state" yaml:"ci_state"`

	// ReviewState is "approved", "changes_requested" or "awaiting_review".
	ReviewState string    `json:"review_state" yaml:"review_state"`
	URL         string    `json:"url,omitempty" yaml:"url,omitempty"`
	Created     time.Time `json:"created" yaml:"created"`

	// AgeSeconds is how long the pull request had been open when read.
	AgeSeconds int64 `json:"age_seconds" yaml:"age_seconds"`
}

// OpenIssue is one open issue carrying a label the factory writes.
type OpenIssue struct {
	Number  int       `json:"number" yaml:"number"`
	Title   string    `json:"title" yaml:"title"`
	Labels  []string  `json:"labels" yaml:"labels"`
	URL     string    `json:"url,omitempty" yaml:"url,omitempty"`
	Created time.Time `json:"created" yaml:"created"`

	// AgeSeconds is how long the issue had been open when read.
	AgeSeconds int64 `json:"age_seconds" yaml:"age_seconds"`
}

// OpenWork is one bound project's open work on its forge.
type OpenWork struct {
	ProjectID string `json:"project_id" yaml:"project_id"`

	// Repo is the bound repository as "owner/repo".
	Repo string `json:"repo" yaml:"repo"`

	// Agent is the forge account the binding's token authenticates as; the
	// pull requests listed are the ones it opened.
	Agent string `json:"agent" yaml:"agent"`

	PullRequests []OpenPullRequest `json:"pull_requests" yaml:"pull_requests"`
	Issues       []OpenIssue       `json:"issues" yaml:"issues"`
	ReadAt       time.Time         `json:"read_at" yaml:"read_at"`
}

// SDLCCapableTransport is declared by a transport that carries the SDLC
// service; every transport package asserts it at compile time.
type SDLCCapableTransport interface {
	SupportsSDLC() bool
}

type client struct {
	transport transport.Transport
}

// NewClient creates an SDLC client over the transport.
func NewClient(t transport.Transport) Client {
	if t == nil {
		return nil
	}
	return &client{transport: t}
}

// refuseUnwired fails closed on a transport that does not declare the
// service, naming the transport, rather than surfacing a routing miss.
func (c *client) refuseUnwired(op string) error {
	if capable, ok := c.transport.(SDLCCapableTransport); ok && capable.SupportsSDLC() {
		return nil
	}
	return errors.NewSDLCTransportUnsupported(op, fmt.Sprintf("%T", c.transport))
}

// Bind implements Client.
func (c *client) Bind(ctx context.Context, req *BindRequest) (*ProjectBinding, error) {
	const op = "sdlc.Bind"
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	if req == nil || req.ProjectID == "" {
		return nil, errors.NewInvalidInput(op, "project_id is required")
	}
	if req.Binding.ProjectID == "" {
		req.Binding.ProjectID = req.ProjectID
	}
	if req.Binding.ProjectID != req.ProjectID {
		return nil, errors.NewInvalidInput(op, "binding.project_id must match project_id")
	}
	resp, err := c.transport.Request(ctx, serviceName, "Bind", req)
	if err != nil {
		return nil, err
	}
	return asBinding(resp, op)
}

// Unbind implements Client.
func (c *client) Unbind(ctx context.Context, tenantID, projectID string) error {
	const op = "sdlc.Unbind"
	if err := c.refuseUnwired(op); err != nil {
		return err
	}
	if ctx == nil {
		return errors.NewInvalidInput(op, "context is required")
	}
	if projectID == "" {
		return errors.NewInvalidInput(op, "project_id is required")
	}
	_, err := c.transport.Request(ctx, serviceName, "Unbind", &UnbindRequest{TenantID: tenantID, ProjectID: projectID})
	return err
}

// Binding implements Client.
func (c *client) Binding(ctx context.Context, tenantID, projectID string) (*ProjectBinding, error) {
	const op = "sdlc.Binding"
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	if projectID == "" {
		return nil, errors.NewInvalidInput(op, "project_id is required")
	}
	resp, err := c.transport.Request(ctx, serviceName, "Binding", &GetBindingRequest{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return nil, err
	}
	return asBinding(resp, op)
}

// Delivery implements Client.
func (c *client) Delivery(ctx context.Context, tenantID, taskID string) (*Delivery, error) {
	const op = "sdlc.Delivery"
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	if taskID == "" {
		return nil, errors.NewInvalidInput(op, "task_id is required")
	}
	resp, err := c.transport.Request(ctx, serviceName, "Delivery", &GetDeliveryRequest{TenantID: tenantID, TaskID: taskID})
	if err != nil {
		return nil, err
	}
	delivery, ok := resp.(*Delivery)
	if !ok || delivery == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return delivery, nil
}

// ListForges implements Client.
func (c *client) ListForges(ctx context.Context) (*ListForgesResponse, error) {
	const op = "sdlc.ListForges"
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	resp, err := c.transport.Request(ctx, serviceName, "ListForges", &ListForgesRequest{})
	if err != nil {
		return nil, err
	}
	forges, ok := resp.(*ListForgesResponse)
	if !ok || forges == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return forges, nil
}

// Onboard implements Client.
func (c *client) Onboard(ctx context.Context, tenantID, projectID string) (*OnboardingReport, error) {
	const op = "sdlc.Onboard"
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	if projectID == "" {
		return nil, errors.NewInvalidInput(op, "project_id is required")
	}
	resp, err := c.transport.Request(ctx, serviceName, "Onboard", &OnboardRequest{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return nil, err
	}
	report, ok := resp.(*OnboardingReport)
	if !ok || report == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return report, nil
}

// OnboardRepo implements Client.
func (c *client) OnboardRepo(ctx context.Context, req *RepoOnboardRequest) (*RepoOnboardingReport, error) {
	const op = "sdlc.OnboardRepo"
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	if req == nil || req.Repo == "" || req.Like == "" {
		return nil, errors.NewInvalidInput(op, "repo and like are required")
	}
	resp, err := c.transport.Request(ctx, serviceName, "OnboardRepo", req)
	if err != nil {
		return nil, err
	}
	report, ok := resp.(*RepoOnboardingReport)
	if !ok || report == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return report, nil
}

// Conformance implements Client.
func (c *client) Conformance(ctx context.Context, tenantID, projectID string) (*ConformanceReport, error) {
	const op = "sdlc.Conformance"
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	if projectID == "" {
		return nil, errors.NewInvalidInput(op, "project_id is required")
	}
	resp, err := c.transport.Request(ctx, serviceName, "Conformance", &ConformanceRequest{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return nil, err
	}
	report, ok := resp.(*ConformanceReport)
	if !ok || report == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return report, nil
}

// OpenWork implements Client.
func (c *client) OpenWork(ctx context.Context, tenantID, projectID string) (*OpenWork, error) {
	const op = "sdlc.OpenWork"
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	if projectID == "" {
		return nil, errors.NewInvalidInput(op, "project_id is required")
	}
	resp, err := c.transport.Request(ctx, serviceName, "OpenWork", &OpenWorkRequest{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return nil, err
	}
	work, ok := resp.(*OpenWork)
	if !ok || work == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return work, nil
}

// Reviewer implements Client.
func (c *client) Reviewer(ctx context.Context, tenantID, projectID string, pullRequest int) (*ReviewerSelection, error) {
	return c.reviewerCall(ctx, "sdlc.Reviewer", "Reviewer",
		&ReviewerRequest{TenantID: tenantID, ProjectID: projectID, PullRequest: pullRequest}, projectID, pullRequest)
}

// SetReviewer implements Client.
func (c *client) SetReviewer(ctx context.Context, req *SetReviewerRequest) (*ReviewerSelection, error) {
	const op = "sdlc.SetReviewer"
	if req == nil {
		return nil, errors.NewInvalidInput(op, "request is required")
	}
	if req.Profile == "" {
		return nil, errors.NewInvalidInput(op, "profile is required; clear the override to review with the default")
	}
	return c.reviewerCall(ctx, op, "SetReviewer", req, req.ProjectID, req.PullRequest)
}

// ClearReviewer implements Client.
func (c *client) ClearReviewer(ctx context.Context, tenantID, projectID string, pullRequest int) (*ReviewerSelection, error) {
	return c.reviewerCall(ctx, "sdlc.ClearReviewer", "ClearReviewer",
		&ReviewerRequest{TenantID: tenantID, ProjectID: projectID, PullRequest: pullRequest}, projectID, pullRequest)
}

// AdoptIssue implements Client.
func (c *client) AdoptIssue(ctx context.Context, req *AdoptIssueRequest) (*Adoption, error) {
	const op = "sdlc.AdoptIssue"
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	switch {
	case ctx == nil:
		return nil, errors.NewInvalidInput(op, "context is required")
	case req == nil:
		return nil, errors.NewInvalidInput(op, "request is required")
	case req.ProjectID == "":
		return nil, errors.NewInvalidInput(op, "project_id is required")
	case req.Issue <= 0:
		return nil, errors.NewInvalidInput(op, "issue must be a positive issue number")
	case req.PullRequest < 0:
		return nil, errors.NewInvalidInput(op, "pull_request must be a positive pull request number, or omitted")
	}
	resp, err := c.transport.Request(ctx, serviceName, "AdoptIssue", req)
	if err != nil {
		return nil, err
	}
	adoption, ok := resp.(*Adoption)
	if !ok || adoption == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return adoption, nil
}

// reviewerCall is the shared body of the three reviewer-override verbs.
func (c *client) reviewerCall(ctx context.Context, op, method string, req interface{}, projectID string, pullRequest int) (*ReviewerSelection, error) {
	if err := c.refuseUnwired(op); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	if projectID == "" {
		return nil, errors.NewInvalidInput(op, "project_id is required")
	}
	if pullRequest <= 0 {
		return nil, errors.NewInvalidInput(op, "pull_request must be a positive pull request number")
	}
	resp, err := c.transport.Request(ctx, serviceName, method, req)
	if err != nil {
		return nil, err
	}
	selection, ok := resp.(*ReviewerSelection)
	if !ok || selection == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return selection, nil
}

func asBinding(resp interface{}, op string) (*ProjectBinding, error) {
	binding, ok := resp.(*ProjectBinding)
	if !ok || binding == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return binding, nil
}
