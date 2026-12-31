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
	"errors"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// Sentinel errors
// =============================================================================

var (
	// ErrNotFound indicates a record does not exist.
	ErrNotFound = errors.New("sdlc: record not found")

	// ErrAlreadyExists indicates a record already exists.
	ErrAlreadyExists = errors.New("sdlc: record already exists")

	// ErrVersionConflict indicates a guarded write lost to a concurrent one.
	ErrVersionConflict = errors.New("sdlc: version conflict")

	// ErrInvalidInput indicates a caller-supplied value was refused.
	ErrInvalidInput = errors.New("sdlc: invalid input")

	// ErrStrategyNotRegistered indicates a branching or merge strategy name
	// nothing registered.
	ErrStrategyNotRegistered = errors.New("sdlc: strategy not registered")

	// ErrBackend indicates a storage or forge backend failed.
	ErrBackend = errors.New("sdlc: backend failure")

	// ErrGuardedWriteUnsupported indicates a tenant store that cannot decide
	// a contested write. A version-guarded write is refused over such a store
	// rather than emulated with a read and an unguarded put; it is carried
	// inside a BackendError.
	ErrGuardedWriteUnsupported = errors.New("sdlc: store cannot perform guarded writes")

	// ErrForgeNotRegistered indicates no adapter is registered for a forge type.
	ErrForgeNotRegistered = errors.New("sdlc: forge backend not registered")

	// ErrForgeUnsupported indicates the forge does not support an operation.
	ErrForgeUnsupported = errors.New("sdlc: forge does not support this operation")

	// ErrForgeWriteNotApplied indicates the forge accepted a write that its
	// read-back does not show.
	ErrForgeWriteNotApplied = errors.New("sdlc: forge accepted a write that did not take effect")

	// ErrCIHostDefect indicates a red pipeline that no change to the code
	// could turn green: the machine is broken, and an operator has to look.
	ErrCIHostDefect = errors.New("sdlc: continuous integration failed on a host defect")

	// ErrPullRequestClosedUnmerged indicates a delivery whose pull request
	// was closed without merging. The attempt ends as superseded.
	ErrPullRequestClosedUnmerged = errors.New("sdlc: pull request closed without merging")

	// ErrWebhookUnverified indicates a webhook signature did not verify.
	ErrWebhookUnverified = errors.New("sdlc: webhook signature did not verify")

	// ErrForgeNotReady indicates the forge has not finished computing the
	// state an operation needs (a pull request's mergeability, typically).
	ErrForgeNotReady = errors.New("sdlc: forge has not finished computing this state")

	// ErrCustodyCredentialAbsent indicates no custody credential is configured
	// for token minting.
	ErrCustodyCredentialAbsent = errors.New("sdlc: no custody credential configured for token minting")

	// ErrWebhookSecretMissing indicates a binding names no webhook secret, or
	// the named secret resolved empty.
	ErrWebhookSecretMissing = errors.New("sdlc: no webhook verification secret is configured")

	// ErrWebhookPublicURLMissing indicates a binding asks for webhook
	// deliveries on a node with no public webhook URL.
	ErrWebhookPublicURLMissing = errors.New("sdlc: this node has no webhook public URL")

	// ErrWebhookRepoMismatch indicates a delivery describes a repository other
	// than the one the binding names.
	// ErrWebhookRepoMismatch indicates a delivery describes a repository other
	// than the one the binding names.
	ErrWebhookRepoMismatch = errors.New("sdlc: delivery names a different repository than the binding")

	// ErrTaskSourceRepoMismatch indicates a task source describes a repository
	// other than the one the binding names.
	ErrTaskSourceRepoMismatch = errors.New("sdlc: task source names a different repository than the binding")

	// ErrMergeNotReadyExhausted indicates the forge stayed not-ready past the
	// merge retry bound.
	ErrMergeNotReadyExhausted = errors.New("sdlc: the forge did not become ready within the retry bound")

	// ErrMergeConflict indicates the forge settled on the pull request not
	// being mergeable into its base: the change conflicts with it, and only a
	// merge of the base into the branch can make it mergeable again.
	ErrMergeConflict = errors.New("sdlc: pull request conflicts with its base branch")

	// ErrHeadMoved indicates the pull request's head is no longer the head
	// the review judged.
	ErrHeadMoved = errors.New("sdlc: pull request head moved since it was reviewed")

	// ErrNoChanges indicates an attempt produced nothing to publish.
	ErrNoChanges = errors.New("sdlc: the attempt produced no changes to publish")

	// ErrUnsignedCommit is returned when a commit the attempt would publish
	// is not signed by the attempt's signing key.
	ErrUnsignedCommit = errors.New("sdlc: an outgoing commit is not signed by the attempt's key")

	// ErrUntracedBrief is returned when a lane brief is asked for from a
	// spec that names neither a SPEC row nor the owner's words.
	ErrUntracedBrief = errors.New("sdlc: a lane brief names neither a SPEC row nor the owner's words")

	// ErrBriefIncomplete is returned when a lane brief lacks a line the
	// worker needs: turn budget, file map, expected edit, acceptance, or a
	// resume reason on a resume.
	ErrBriefIncomplete = errors.New("sdlc: a lane brief is missing a required line")

	// ErrAttributionTrailer is returned when a commit the attempt would
	// publish carries an AI attribution trailer in its message.
	ErrAttributionTrailer = errors.New("sdlc: an outgoing commit carries an AI attribution trailer")

	// ErrDeliveryAbsent indicates a lifecycle moment ran for a task whose
	// attempt has no Delivery record, so Prepare never completed.
	ErrDeliveryAbsent = errors.New("sdlc: no delivery recorded for this attempt")

	// ErrTaskNotForgeIssue indicates a task's provenance is not a forge
	// issue, so the module cannot act on it.
	ErrTaskNotForgeIssue = errors.New("sdlc: task does not originate from a forge issue")

	// ErrUnavailable indicates the module is not running on this node.
	ErrUnavailable = errors.New("sdlc: the module is not running on this node")
)

// =============================================================================
// Record errors
// =============================================================================

// NotFoundError reports a record that does not exist.
type NotFoundError struct {
	Entity   string
	TenantID string
	ID       string
}

// Error implements the error interface.
func (e *NotFoundError) Error() string {
	return "sdlc: " + e.Entity + " " + e.ID + " not found in tenant " + e.TenantID
}

// Unwrap returns the sentinel for errors.Is support.
func (e *NotFoundError) Unwrap() error { return ErrNotFound }

// AlreadyExistsError reports a record that already exists.
type AlreadyExistsError struct {
	Entity   string
	TenantID string
	ID       string
}

// Error implements the error interface.
func (e *AlreadyExistsError) Error() string {
	return "sdlc: " + e.Entity + " " + e.ID + " already exists in tenant " + e.TenantID
}

// Unwrap returns the sentinel for errors.Is support.
func (e *AlreadyExistsError) Unwrap() error { return ErrAlreadyExists }

// VersionConflictError reports a guarded write that found the record changed
// underneath it. The caller re-reads and decides again; it never retries the
// same write blind.
type VersionConflictError struct {
	Entity   string
	TenantID string
	ID       string
	Expected int64
}

// Error implements the error interface.
func (e *VersionConflictError) Error() string {
	return "sdlc: " + e.Entity + " " + e.ID + " changed underneath this write (expected version " +
		strconv.FormatInt(e.Expected, 10) + ")"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *VersionConflictError) Unwrap() error { return ErrVersionConflict }

// ProjectDeletingError refuses a bind of a project whose delete is in flight
// (go-quicbaas#1303). The bind's binding is withdrawn before this returns, so
// nothing is left on a project about to be deleted. It is a version conflict:
// retrying after the delete settles either binds a project that survived, or
// finds the project gone.
type ProjectDeletingError struct {
	TenantID  string
	ProjectID string
}

// Error implements the error interface.
func (e *ProjectDeletingError) Error() string {
	return "sdlc: project " + e.ProjectID + " is being deleted; the bind was withdrawn, retry once the delete settles"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *ProjectDeletingError) Unwrap() error { return ErrVersionConflict }

// BindInProgressError refuses a bind, unbind or onboard while another bind,
// unbind or onboard of the same project holds a live bind lease
// (go-quicbaas#1679, #3146). It is a
// version conflict: the caller retries once the other settles.
type BindInProgressError struct {
	TenantID  string
	ProjectID string
}

// Error implements the error interface.
func (e *BindInProgressError) Error() string {
	return "sdlc: project " + e.ProjectID + " is already being bound or unbound; retry once that settles"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *BindInProgressError) Unwrap() error { return ErrVersionConflict }

// BindWithdrawError reports a bind that had to withdraw its binding (a delete
// of the project was in flight, or the fence could not be read) and could not.
// The binding may still stand on a project that is being deleted; the cause
// says why the withdrawal failed.
type BindWithdrawError struct {
	TenantID  string
	ProjectID string
	Cause     error
}

// Error implements the error interface.
func (e *BindWithdrawError) Error() string {
	return "sdlc: bind of project " + e.ProjectID + " could not be withdrawn from a delete in flight: " + e.Cause.Error()
}

// Unwrap returns the cause for errors.Is and errors.As support.
func (e *BindWithdrawError) Unwrap() error { return e.Cause }

// InvalidInputError reports a caller-supplied value that was refused.
type InvalidInputError struct {
	Field   string
	Message string
}

// Error implements the error interface.
func (e *InvalidInputError) Error() string {
	return "sdlc: invalid " + e.Field + ": " + e.Message
}

// Unwrap returns the sentinel for errors.Is support.
func (e *InvalidInputError) Unwrap() error { return ErrInvalidInput }

// ProfileConflictError reports a binding whose settings leave a link of its
// SDLC profile's artifact chain off. It is a refused input, so it unwraps
// to ErrInvalidInput and every transport answers it as one.
type ProfileConflictError struct {
	Profile SDLCProfile
	Stage   ArtifactStage
	Field   string
	Want    string
}

// Error implements the error interface.
func (e *ProfileConflictError) Error() string {
	return "sdlc: invalid " + e.Field + ": the " + string(e.Profile) + " profile requires " + e.Want +
		" (artifact chain link " + string(e.Stage) + ")"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *ProfileConflictError) Unwrap() error { return ErrInvalidInput }

// ProfileStrategyRefusedError reports a branching strategy the binding's
// profile does not admit (owner decision F4: the ai-native profile admits
// github-flow and trunk-based).
type ProfileStrategyRefusedError struct {
	Profile  SDLCProfile
	Strategy string
	Admitted []string
}

// Error implements the error interface.
func (e *ProfileStrategyRefusedError) Error() string {
	return "sdlc: invalid strategy: the " + string(e.Profile) + " profile does not admit strategy " +
		strconv.Quote(e.Strategy) + "; it admits " + strings.Join(e.Admitted, " and ")
}

// Unwrap returns the sentinel for errors.Is support.
func (e *ProfileStrategyRefusedError) Unwrap() error { return ErrInvalidInput }

// PlanNotFirstError reports an epic branch whose first commit past its base
// does not carry the epic's plan. It is the worker's to fix while that commit
// is not pushed, and a person's after that.
type PlanNotFirstError struct {
	// Epic is the epic's issue number.
	Epic int
	// Path is the plan the first commit must add or change.
	Path string
	// Commit is the branch's first commit, empty when it has none.
	Commit string
}

// Error implements the error interface.
func (e *PlanNotFirstError) Error() string {
	msg := "sdlc: the branch of epic #" + strconv.Itoa(e.Epic) + " must carry " + e.Path + " in its first commit"
	if e.Commit == "" {
		return msg + "; it has no commit past its base"
	}
	return msg + "; " + e.Commit + " does not"
}

// RepoURLRefusedError reports a repository URL outside the operator's
// allowlist of forge hosts.
type RepoURLRefusedError struct {
	RepoURL string
	Reason  string
}

// Error implements the error interface.
func (e *RepoURLRefusedError) Error() string {
	return "sdlc: repository url " + strconv.Quote(e.RepoURL) + " refused: " + e.Reason +
		"; allowed are ssh:// and https:// against hosts in sdlc.repo_hosts"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *RepoURLRefusedError) Unwrap() error { return ErrInvalidInput }

// VerificationCommandRefusedError reports a binding verification command the
// operator's allowlist (orchestration.verification_commands) does not carry.
//
// THE COMMAND IS RENDERED, deliberately: it is the binding's own text, the
// caller who wrote it is the one refused, and "which command" is the whole of
// what they need to fix. It is the same text the guard already renders as the
// criterion's name when it refuses the command at validation.
type VerificationCommandRefusedError struct {
	// Index is the command's position in the binding's verification list.
	Index int

	// Command is the refused command, trimmed.
	Command string
}

// Error implements the error interface.
func (e *VerificationCommandRefusedError) Error() string {
	return "sdlc: verification[" + strconv.Itoa(e.Index) + "] " + strconv.Quote(e.Command) +
		" is not in the operator allowlist (orchestration.verification_commands)"
}

// Unwrap returns both sentinels: the binding is refused input, and the refusal
// is the execution guard's.
func (e *VerificationCommandRefusedError) Unwrap() []error {
	return []error{ErrInvalidInput, orchestration.ErrCommandRefused}
}

// ContextRepoRefusedError reports a project context repository the worker
// could not clone, naming it; Err says why.
type ContextRepoRefusedError struct {
	Name string
	Err  error
}

// Error implements the error interface.
func (e *ContextRepoRefusedError) Error() string {
	return "sdlc: context repository " + strconv.Quote(e.Name) + " refused: " + e.Err.Error()
}

// Unwrap returns the cause, which carries ErrInvalidInput.
func (e *ContextRepoRefusedError) Unwrap() error { return e.Err }

// TriggerLabelCollisionError reports a trigger label that is also one of the
// binding's display labels. The trigger is how a person hands an issue over;
// a display label the module writes must never be the same string, or the
// module would hand issues to itself.
type TriggerLabelCollisionError struct {
	Key   string
	Label string
}

// Error implements the error interface.
func (e *TriggerLabelCollisionError) Error() string {
	return "sdlc: trigger label " + strconv.Quote(e.Label) + " is also the display label for " + e.Key +
		"; the module would re-trigger every issue it labels"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *TriggerLabelCollisionError) Unwrap() error { return ErrInvalidInput }

// StrategyNotRegisteredError reports a strategy name nothing registered.
//
// It carries what IS registered so the refusal tells an operator which name
// to use instead of only which one failed.
type StrategyNotRegisteredError struct {
	Name      string
	Available []string
}

// Error implements the error interface.
func (e *StrategyNotRegisteredError) Error() string {
	msg := "sdlc: no strategy registered under " + quoteName(e.Name)
	if len(e.Available) > 0 {
		msg += "; available: " + strings.Join(e.Available, ", ")
	}
	return msg
}

// Unwrap returns the sentinel for errors.Is support.
func (e *StrategyNotRegisteredError) Unwrap() error { return ErrStrategyNotRegistered }

// BackendError reports a storage or forge failure beneath an operation.
type BackendError struct {
	Op    string
	Cause error
}

// Error implements the error interface.
func (e *BackendError) Error() string {
	return "sdlc: " + e.Op + ": " + e.Cause.Error()
}

// Unwrap returns the sentinel and the cause for errors.Is/As support.
func (e *BackendError) Unwrap() []error { return []error{ErrBackend, e.Cause} }

func backendError(op string, cause error) error {
	return &BackendError{Op: op, Cause: cause}
}

// =============================================================================
// Forge errors
// =============================================================================

// ForgeNotRegisteredError reports a forge type with no adapter.
//
// It carries the forge types that DO have one: gitea, github and gitlab are
// all selectable on a binding, and only the ones with a registered adapter
// can deliver, so the refusal has to say which those are.
type ForgeNotRegisteredError struct {
	Type      ForgeType
	Available []ForgeType
}

// Error implements the error interface.
func (e *ForgeNotRegisteredError) Error() string {
	msg := "sdlc: no forge backend registered for " + quoteName(string(e.Type))
	if len(e.Available) > 0 {
		names := make([]string, 0, len(e.Available))
		for _, forge := range e.Available {
			names = append(names, string(forge))
		}
		msg += "; available: " + strings.Join(names, ", ")
	}
	return msg
}

// Unwrap returns the sentinel for errors.Is support.
func (e *ForgeNotRegisteredError) Unwrap() error { return ErrForgeNotRegistered }

// ForgeUnsupportedError reports a capability the forge lacks.
type ForgeUnsupportedError struct {
	Type       ForgeType
	Capability string
}

// Error implements the error interface.
func (e *ForgeUnsupportedError) Error() string {
	return "sdlc: " + string(e.Type) + " does not support " + e.Capability
}

// Unwrap returns the sentinel for errors.Is support.
func (e *ForgeUnsupportedError) Unwrap() error { return ErrForgeUnsupported }

// CIHostDefectError reports a red pipeline that belongs to an operator rather
// than to a coding agent.
//
// IT TRAVELS AS AN ERROR SO THE RUN PARKS RATHER THAN RE-DELEGATES. A
// validation that merely FAILS sends the work back to the worker for another
// attempt, which is exactly the response that cost 1.5M tokens on 2026-09-12:
// no change an agent could author fixes a registry the host cannot reach or a
// module-resolution environment that is not there. The SDLC runner recognises
// this type and parks the task with TaskBlockKindEscalated, which posts Reason
// to the forge issue a person is watching.
//
// It is also what a spent re-run budget becomes. A void red is re-run
// automatically, but a host that keeps answering void is a host, and the
// escalation says how many times it was asked.
type CIHostDefectError struct {
	// HeadSHA is the head whose pipeline is red.
	HeadSHA string

	// Reason is the whole account an operator reads: which checks, which
	// signature, and the evidence each rests on.
	Reason string
}

// Error implements the error interface.
func (e *CIHostDefectError) Error() string {
	return "sdlc: continuous integration on " + shortSHA(e.HeadSHA) + " failed on a host defect: " + e.Reason
}

// Unwrap returns the sentinel for errors.Is support.
func (e *CIHostDefectError) Unwrap() error { return ErrCIHostDefect }

// ParkReason is the text the run parks the task with.
func (e *CIHostDefectError) ParkReason() string { return e.Reason }

// PullRequestClosedUnmergedError reports a delivery whose pull request was
// closed without merging (go-quicbaas#1054).
//
// IT TRAVELS AS AN ERROR SO THE RUN CONCLUDES RATHER THAN RE-DELEGATES, which
// is how CIHostDefectError is handled too. A gate that merely FAILED would
// send the closed pull request back to the worker for another round and,
// once the rounds were spent, park it with a question for the owner. The SDLC
// runner recognises this type and concludes the attempt `superseded`.
type PullRequestClosedUnmergedError struct {
	// TaskID is the attempt's task.
	TaskID string

	// Number is the pull request that was closed.
	Number int
}

// Error implements the error interface.
func (e *PullRequestClosedUnmergedError) Error() string {
	return "sdlc: task " + e.TaskID + ": pull request #" + strconv.Itoa(e.Number) + " was closed without merging"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *PullRequestClosedUnmergedError) Unwrap() error { return ErrPullRequestClosedUnmerged }

// ForgeWriteNotAppliedError reports a write the forge accepted but whose
// read-back does not show.
type ForgeWriteNotAppliedError struct {
	Type      ForgeType
	Operation string
	Subject   string
	Want      string
	Got       string
}

// Error implements the error interface.
func (e *ForgeWriteNotAppliedError) Error() string {
	msg := "sdlc: " + string(e.Type) + " accepted " + e.Operation + " on " + e.Subject +
		" but the change did not take effect"
	if e.Want != "" || e.Got != "" {
		msg += " (want " + e.Want + ", got " + e.Got + ")"
	}
	return msg
}

// Unwrap returns the sentinel for errors.Is support.
func (e *ForgeWriteNotAppliedError) Unwrap() error { return ErrForgeWriteNotApplied }

// ForgeNotReadyError reports a state the forge has not finished computing.
type ForgeNotReadyError struct {
	Type      ForgeType
	Operation string
	Subject   string
	Detail    string

	// Cause is set when the not-ready answer was reached by reconciliation
	// rather than said by the forge: a merge the forge never answered, read
	// back still open. It keeps the unanswered call in the chain, so a retry
	// bound spent on it is attributed to the forge rather than to the work.
	Cause error
}

// Error implements the error interface.
func (e *ForgeNotReadyError) Error() string {
	msg := "sdlc: " + string(e.Type) + " is not ready to " + e.Operation + " " + e.Subject
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	return msg
}

// Unwrap returns the sentinel and any cause for errors.Is/As support.
func (e *ForgeNotReadyError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrForgeNotReady}
	}
	return []error{ErrForgeNotReady, e.Cause}
}

// WebhookUnverifiedError reports a delivery whose signature did not verify.
type WebhookUnverifiedError struct {
	Type   ForgeType
	Reason string
}

// Error implements the error interface.
func (e *WebhookUnverifiedError) Error() string {
	return "sdlc: " + string(e.Type) + " webhook signature did not verify: " + e.Reason
}

// Unwrap returns the sentinel for errors.Is support.
func (e *WebhookUnverifiedError) Unwrap() error { return ErrWebhookUnverified }

// WebhookSecretMissingError reports a binding that cannot verify deliveries.
type WebhookSecretMissingError struct {
	ProjectID string
	Reason    string
}

// Error implements the error interface.
func (e *WebhookSecretMissingError) Error() string {
	return "sdlc: project " + e.ProjectID + " cannot verify webhook deliveries: " + e.Reason
}

// Unwrap returns the sentinel for errors.Is support.
func (e *WebhookSecretMissingError) Unwrap() error { return ErrWebhookSecretMissing }

// WebhookPublicURLMissingError reports a binding that asks for webhook
// deliveries on a node that takes none: sdlc.webhook.public_url is unset, so
// there is no origin a forge could deliver to (go-quicbaas#2225).
type WebhookPublicURLMissingError struct {
	ProjectID string
}

// Error implements the error interface.
func (e *WebhookPublicURLMissingError) Error() string {
	return "sdlc: project " + e.ProjectID + " names a webhook secret, but this node takes no webhook deliveries: " +
		"set sdlc.webhook.public_url, or drop the binding's webhook secret to make it poll-only"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *WebhookPublicURLMissingError) Unwrap() error { return ErrWebhookPublicURLMissing }

// WebhookRepoMismatchError reports a delivery about a repository the binding
// does not name.
type WebhookRepoMismatchError struct {
	ProjectID  string
	Configured RepoRef
	Delivered  RepoRef
}

// Error implements the error interface.
func (e *WebhookRepoMismatchError) Error() string {
	return "sdlc: project " + e.ProjectID + " is bound to " + e.Configured.String() +
		" but the delivery describes " + e.Delivered.String()
}

// Unwrap returns the sentinel for errors.Is support.
func (e *WebhookRepoMismatchError) Unwrap() error { return ErrWebhookRepoMismatch }

// TriageWakeError reports a triage pass a verified webhook delivery could not
// start. It never fails the delivery — the periodic backstop still triages
// the project — so it travels on WebhookIngestResult for the caller to log.
// TaskSourceRepoMismatchError reports a task source about a repository the
// binding does not name.
type TaskSourceRepoMismatchError struct {
	TaskID    string
	ProjectID string
	Binding   RepoRef
	Source    RepoRef
}

// Error implements the error interface.
func (e *TaskSourceRepoMismatchError) Error() string {
	return "sdlc: task " + e.TaskID + " in project " + e.ProjectID + " is bound to " + e.Binding.String() +
		" but the task source describes " + e.Source.String()
}

// Unwrap returns the sentinel for errors.Is support.
func (e *TaskSourceRepoMismatchError) Unwrap() error { return ErrTaskSourceRepoMismatch }

type TriageWakeError struct {
	TenantID  string
	ProjectID string
	Cause     error
}

// Error implements the error interface.
func (e *TriageWakeError) Error() string {
	return "sdlc: webhook could not wake triage for project " + e.ProjectID + ": " + e.Cause.Error()
}

// Unwrap returns the sentinel and the cause for errors.Is/As support.
func (e *TriageWakeError) Unwrap() []error { return []error{ErrBackend, e.Cause} }

// MergeNotReadyExhaustedError reports a merge that stayed not-ready past the
// retry bound.
type MergeNotReadyExhaustedError struct {
	Subject  string
	Attempts int
	Last     error
}

// Error implements the error interface.
func (e *MergeNotReadyExhaustedError) Error() string {
	msg := "sdlc: " + e.Subject + " was still not ready to merge after " +
		strconv.Itoa(e.Attempts) + " attempt(s)"
	if e.Last != nil {
		msg += ": " + e.Last.Error()
	}
	return msg
}

// Unwrap returns the sentinel and the last refusal for errors.Is/As support.
//
// The last refusal is kept in the chain so its cause is: a bound spent on a
// merge the forge never answered is the forge's fault, and the engine can only
// say so if it can see the unanswered call.
func (e *MergeNotReadyExhaustedError) Unwrap() []error {
	if e.Last == nil {
		return []error{ErrMergeNotReadyExhausted}
	}
	return []error{ErrMergeNotReadyExhausted, e.Last}
}

// MergeConflictError reports a pull request the forge still held not mergeable
// once the not-ready retry bound was spent, on the head the review approved.
//
// It is a verdict about the WORK, not about the forge: the base moved under
// the change and the two no longer merge. Nothing retrying the merge can fix
// it, and nothing about it is the environment's fault. The runner answers it
// with a merge round on the same branch and pull request: the worker merges
// the base into the branch, and the branch is never rewritten.
type MergeConflictError struct {
	Subject  string
	Base     string
	Head     string
	Attempts int
}

// Error implements the error interface.
func (e *MergeConflictError) Error() string {
	return "sdlc: " + e.Subject + " at " + e.Head + " conflicts with its base " + e.Base +
		": the forge still reported it not mergeable after " + strconv.Itoa(e.Attempts) + " attempt(s)"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *MergeConflictError) Unwrap() error { return ErrMergeConflict }

// HeadMovedError reports a pull request whose head is no longer the one the
// review judged, so the approval no longer covers what would merge.
type HeadMovedError struct {
	Subject  string
	Reviewed string
	Current  string
}

// Error implements the error interface.
func (e *HeadMovedError) Error() string {
	return "sdlc: " + e.Subject + " head moved from reviewed " + e.Reviewed + " to " + e.Current +
		"; the approval does not cover the current head"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *HeadMovedError) Unwrap() error { return ErrHeadMoved }

// NoChangesError reports an attempt that left the worktree identical to its
// base, so there is nothing to commit, push or review.
//
// IT IS THE EXCEPTION NOW, NOT THE RULE. A turn that changed nothing and said
// why — a question, a rule it may not break, an environment that would not
// build — parks the task instead (turn.go). This error is what is left: a
// worker that reported work on a tree it did not touch, which is a failure of
// the work and is charged as one.
type NoChangesError struct {
	TaskID  string
	WorkDir string

	// Reply is what the worker said on the turn that changed nothing, so the
	// task result carries the account of the attempt rather than only the
	// fact that it produced no diff.
	Reply string
}

// Error implements the error interface.
func (e *NoChangesError) Error() string {
	msg := "sdlc: task " + e.TaskID + " produced no changes in " + e.WorkDir
	if reply := publicOutput(e.Reply); reply != "" {
		msg += "\n\nThe worker's last turn said:\n" + reply
	}
	return msg
}

// Unwrap returns the sentinel for errors.Is support.
func (e *NoChangesError) Unwrap() error { return ErrNoChanges }

// UnsignedCommitError reports an outgoing commit that is not signed by the
// attempt's signing key: a commit the worker made with signing switched off,
// or signed with some other key.
//
// PUBLISHING IT IS REFUSED, NOT REPAIRED. Re-signing means rewriting the
// commit, and a branch is never rewritten once it may have been pushed. A
// worker commits under the checkout's signing configuration by default, so
// an unsigned commit is a worker that went out of its way to make one.
type UnsignedCommitError struct {
	TaskID string

	// Commit is the first outgoing commit that failed the check.
	Commit string

	// Status is git's %G? verdict for it: N (no signature), B (bad), U or E
	// (a signature by a key the allowed_signers file does not admit, or one
	// git could not check), or G when the signature is good but by another
	// key.
	Status string

	// Signer is the fingerprint git reported for the signing key (%GF),
	// empty when there is none.
	Signer string
}

// Error implements the error interface.
func (e *UnsignedCommitError) Error() string {
	msg := "sdlc: task " + e.TaskID + ": commit " + e.Commit +
		" is not signed by the attempt's key (git signature status " + strconv.Quote(e.Status)
	if e.Signer != "" {
		msg += ", signer " + e.Signer
	}
	return msg + ")"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *UnsignedCommitError) Unwrap() error { return ErrUnsignedCommit }

// UntracedBriefError reports a lane brief spec that traces to neither a
// SPEC row nor the owner's words, so no brief is rendered from it.
type UntracedBriefError struct {
	// Objective is the spec's objective, naming the brief refused.
	Objective string
}

// Error implements the error interface.
func (e *UntracedBriefError) Error() string {
	return "sdlc: lane brief " + strconv.Quote(e.Objective) + " names neither a SPEC row nor the owner's words"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *UntracedBriefError) Unwrap() error { return ErrUntracedBrief }

// MissingBriefLineError reports every required line a lane brief lacks, in
// the order ValidateLaneBrief checks them.
type MissingBriefLineError struct {
	// Missing names each gap, e.g. "Turn budget" or "Expected edit".
	Missing []string
}

// Error implements the error interface.
func (e *MissingBriefLineError) Error() string {
	return "sdlc: lane brief is missing a required line: " + strings.Join(e.Missing, ", ")
}

// Unwrap returns the sentinel for errors.Is support.
func (e *MissingBriefLineError) Unwrap() error { return ErrBriefIncomplete }

// AttributionTrailerError reports an outgoing commit whose message carries an
// AI attribution trailer (a Co-Authored-By naming an AI tool, or a "Generated
// with" footer). The push is refused before it reaches the forge.
type AttributionTrailerError struct {
	TaskID string

	// Commit is the first outgoing commit whose message matched.
	Commit string

	// Line is the offending message line, trimmed.
	Line string
}

// Error implements the error interface.
func (e *AttributionTrailerError) Error() string {
	return "sdlc: task " + e.TaskID + ": commit " + e.Commit +
		" carries an AI attribution trailer: " + strconv.Quote(e.Line)
}

// Unwrap returns the sentinel for errors.Is support.
func (e *AttributionTrailerError) Unwrap() error { return ErrAttributionTrailer }

// TaskNotForgeIssueError reports a task the module was asked to act on that
// did not originate from a forge issue.
type TaskNotForgeIssueError struct {
	TaskID string
	Kind   string
}

// Error implements the error interface.
func (e *TaskNotForgeIssueError) Error() string {
	return "sdlc: task " + e.TaskID + " originates from " + strconv.Quote(e.Kind) + ", not a forge issue"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *TaskNotForgeIssueError) Unwrap() error { return ErrTaskNotForgeIssue }

// ErrIncompleteResponse indicates a backend answered without the part that
// mattered — misbehaving rather than unavailable.
var ErrIncompleteResponse = errors.New("sdlc: backend answered without the part that mattered")

// IncompleteResponseError reports a backend answer missing what the caller
// needed. It is both a backend failure and specifically an incomplete one.
type IncompleteResponseError struct {
	// Op is the call that answered.
	Op string

	// Missing names what the answer left out.
	Missing string
}

// Error implements the error interface.
func (e *IncompleteResponseError) Error() string {
	return ErrIncompleteResponse.Error() + ": " + e.Op + " returned no " + e.Missing
}

// Unwrap reports both sentinels for errors.Is support.
func (e *IncompleteResponseError) Unwrap() []error {
	return []error{ErrBackend, ErrIncompleteResponse}
}

// ErrChangedFilesTruncated indicates a forge capped a pull request's
// changed-file listing, so the listing is not the whole change.
var ErrChangedFilesTruncated = errors.New("sdlc: forge truncated the changed-file listing")

// ChangedFilesTruncatedError reports a changed-file listing the forge cut
// short: a reader of it would miss files the change touches.
type ChangedFilesTruncatedError struct {
	// Type is the forge that capped the listing.
	Type ForgeType

	// Subject names the pull request, as owner/repo#number.
	Subject string

	// Listed is how many files the forge did return.
	Listed int
}

// Error implements the error interface.
func (e *ChangedFilesTruncatedError) Error() string {
	return ErrChangedFilesTruncated.Error() + ": " + string(e.Type) + " listed " +
		strconv.Itoa(e.Listed) + " files of " + e.Subject + " and stopped"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *ChangedFilesTruncatedError) Unwrap() error { return ErrChangedFilesTruncated }

// quoteName renders a name in a refusal so an empty one is visible rather
// than swallowed by the surrounding prose.
func quoteName(name string) string {
	if name == "" {
		return "\"\""
	}
	return name
}

// =============================================================================
// Runner errors
// =============================================================================

// ErrRunner indicates the sdlc runner refused or could not drive a job.
var ErrRunner = errors.New("sdlc runner: refused")

// UnknownRunnerStateError reports a job that reached a state this runner does
// not drive — a persisted state from another runner, or a resume point that
// does not belong to this sequence.
type UnknownRunnerStateError struct {
	// State is the state the job was in.
	State string
}

// Error implements the error interface.
func (e *UnknownRunnerStateError) Error() string {
	return ErrRunner.Error() + ": the sdlc runner drives no state " + strconv.Quote(e.State)
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *UnknownRunnerStateError) Unwrap() error { return ErrRunner }

// UnknownTurnActionError reports a classified worker turn whose action this
// runner does not implement.
//
// It cannot arise from a worker's reply — the classification table is closed
// and every outcome names one of three actions — so it is a refusal aimed at
// a future edit that adds an action and forgets the runner's half. Refusing
// is the fail-closed direction: the alternative default, "carry on", would
// send an unchanged tree to verification and review.
type UnknownTurnActionError struct {
	// Action is the action the classification named.
	Action string

	// Outcome is the turn outcome that named it.
	Outcome string
}

// Error implements the error interface.
func (e *UnknownTurnActionError) Error() string {
	return ErrRunner.Error() + ": the sdlc runner performs no turn action " + strconv.Quote(e.Action) +
		" (outcome " + strconv.Quote(e.Outcome) + ")"
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *UnknownTurnActionError) Unwrap() error { return ErrRunner }

// UnknownPostMergeStepError reports a strategy step no executor implements.
// It is a refusal rather than a skip: a back-merge silently not performed is
// a fix lost from the development line.
type UnknownPostMergeStepError struct {
	// Kind is the step kind the strategy declared.
	Kind string
}

// Error implements the error interface.
func (e *UnknownPostMergeStepError) Error() string {
	return ErrRunner.Error() + ": no executor for post-merge step " + strconv.Quote(e.Kind)
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *UnknownPostMergeStepError) Unwrap() error { return ErrRunner }

// WorkerSessionError reports an attempt with no usable worker session.
type WorkerSessionError struct {
	// TaskID is the task the attempt is for.
	TaskID string

	// Message says what was wrong with the session.
	Message string
}

// Error implements the error interface.
func (e *WorkerSessionError) Error() string {
	return ErrRunner.Error() + ": task " + e.TaskID + ": " + e.Message
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *WorkerSessionError) Unwrap() error { return ErrRunner }

// =============================================================================
// A workspace nothing could work in
// =============================================================================
//
// ErrWorkspaceUnfit IS THE ONE TEST A RUNNER MAKES, and both errors below
// satisfy it, because the runner's answer to them is identical: park the task
// for an operator, attribute it to the factory, and DO NOT PROMPT ANYTHING.
// The two differ only in when the fault was provable — one on the daemon
// before a container existed, one inside the container before a token was
// spent — and a caller that had to enumerate them would acquire a third case
// to forget the next time a way to be unfit is found.
var ErrWorkspaceUnfit = errors.New("sdlc: the workspace is not fit for the work")

// WorkspaceCredentialError reports a checkout this spawn holds no credential
// for — an ssh remote with no agent socket, or an https one with no forge token
// — refused on the daemon before any container existed.
//
// IT IS ErrWorkspaceUnfit, which is the whole point of the type. The runner's
// answer is the one it gives every other way of being unfit: park for an
// operator, attribute it to the factory, prompt nothing. A missing credential is
// a CONFIGURATION — the binding's token secret, or the project's git.ssh_key —
// so failing the job instead would spend the task's whole attempt budget on the
// identical refusal and leave an operator reading a run of failures rather than
// one blocked task naming the fix. go-quicbaas#929 is what the unattributed
// version of that cost: one job every fifteen minutes, indefinitely.
type WorkspaceCredentialError struct {
	// ProjectID is the project whose checkout could not be authenticated.
	ProjectID string

	// Cause is the orchestration refusal, which names the repository, the
	// remote and the credential the transport requires.
	Cause error
}

// Error implements the error interface. The engine names an https credential
// by its transport; the one the SDLC declares is the forge token, and that is
// what the operator has to configure, so it is named here.
func (e *WorkspaceCredentialError) Error() string {
	text := ErrRunner.Error() + ": project " + e.ProjectID + ": " + e.Cause.Error()
	var missing *orchestration.CheckoutCredentialMissingError
	if errors.As(e.Cause, &missing) && missing.Need == orchestration.CheckoutCredentialHTTPS {
		text += " (the project's forge token)"
	}
	return text
}

// Unwrap returns the sentinels and the cause, so a caller may test the one
// question a runner asks (is the workspace unfit) or read which repository and
// which credential were missing.
func (e *WorkspaceCredentialError) Unwrap() []error {
	return []error{ErrRunner, ErrWorkspaceUnfit, e.Cause}
}

// WorkspaceRepoRefusedError reports a workspace whose project or context
// repository the operator's allowlist refuses, found when the workspace was
// opened rather than at bind: the project was edited after it was bound, or
// the allowlist changed under it.
//
// IT IS ErrWorkspaceUnfit, for the reason WorkspaceCredentialError is: the fix
// is a configuration, so the task is parked for an operator instead of
// spending its attempts on a refusal that repeats. Cause is the guard's
// refusal -- a *ContextRepoRefusedError naming the context repository, or a
// *RepoURLRefusedError for the project's own remote.
type WorkspaceRepoRefusedError struct {
	// ProjectID is the project whose workspace was refused.
	ProjectID string

	// Cause is the guard's refusal.
	Cause error
}

// Error implements the error interface.
func (e *WorkspaceRepoRefusedError) Error() string {
	return ErrRunner.Error() + ": project " + e.ProjectID + ": " + e.Cause.Error()
}

// Unwrap returns the sentinels and the cause, so a caller may test whether the
// workspace is unfit or read which repository was refused and why.
func (e *WorkspaceRepoRefusedError) Unwrap() []error {
	return []error{ErrRunner, ErrWorkspaceUnfit, e.Cause}
}

// ProjectRecordMissingError reports a job whose project record the daemon does
// not hold. Everything an attempt needs to describe itself — the repository,
// the identity, the workspace root — hangs off it.
//
// IT IS ErrWorkspaceUnfit, and the family comment above predicted this exact
// addition: "a caller that had to enumerate them would acquire a third case to
// forget the next time a way to be unfit is found." This is that third way, and
// it belongs to the family on the family's own terms — provable on the daemon
// before a container existed, refused before a token is spent.
//
// IT USED TO BE AN InvalidInputError, which unwraps to ErrInvalidInput alone.
// prepareWorkspace parks only on ErrWorkspaceUnfit, so the refusal walked past
// the park, out of Run as a plain terminal error, through classifyJobFailure —
// which knows nothing about ErrInvalidInput — and was charged against the task's
// attempt budget as a failure of the WORK. Measured on the burn-in node: two
// jobs resumed after a daemon restart, both charged for a fault that was
// entirely the factory's, both reported as "charged as a failure of the work".
//
// A task whose project is genuinely gone is an operator's to fix, and parking it
// is what puts the fix in front of them instead of spending three attempts
// discovering the same refusal.
type ProjectRecordMissingError struct {
	// TaskID is the attempt that had nothing to describe itself from, empty for
	// a job bound to no task.
	TaskID string

	// ProjectID is the project the job named.
	ProjectID string
}

// Error implements the error interface.
func (e *ProjectRecordMissingError) Error() string {
	msg := ErrRunner.Error() + ": the job carries no project record; the worker's checkout is described from it"
	if e.ProjectID != "" {
		msg += " (project " + e.ProjectID + ")"
	}
	if e.TaskID != "" {
		msg += " (task " + e.TaskID + ")"
	}
	return msg
}

// Unwrap reports the sentinels, so a caller may test the one question a runner
// asks: is the workspace unfit.
func (e *ProjectRecordMissingError) Unwrap() []error {
	return []error{ErrRunner, ErrWorkspaceUnfit}
}

// WorkspaceUnavailableError reports a project whose session has nowhere to
// work: the host that executes it could not provision the named workspace, or
// the host the job's checkout is pinned to is gone or no longer holds it
// (orchestration.ErrSessionWorkspace).
type WorkspaceUnavailableError struct {
	// ProjectID is the project.
	ProjectID string

	// Cause is why, nil when nothing more is known.
	Cause error
}

// Error implements the error interface.
func (e *WorkspaceUnavailableError) Error() string {
	msg := ErrRunner.Error() + ": project " + e.ProjectID + " has no workspace for its worker's checkout"
	if e.Cause != nil {
		return msg + ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap reports the sentinels and the cause for errors.Is/As support.
func (e *WorkspaceUnavailableError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrRunner, ErrWorkspaceUnfit}
	}
	return []error{ErrRunner, ErrWorkspaceUnfit, e.Cause}
}

// WorkspaceUnfitError reports a checkout the pre-flight refused, NAMING THE
// REPOSITORY an operator has to fix.
//
// THE REPOSITORY IS THE WHOLE POINT. The fault this type exists for is a
// context repository a project declared and nobody materialized, and a refusal
// that said only "the workspace is unfit" would send its reader looking at the
// project checkout — which is almost always fine. So the name, the directory
// as the CONTAINER sees it, and what was wrong with it all travel, and they
// reach the issue comment the operator reads.
type WorkspaceUnfitError struct {
	// TaskID is the attempt whose workspace was refused.
	TaskID string

	// Repo is the repository's directory name under the checkout root: the
	// project's own name, or a context repository's.
	Repo string

	// Dir is that directory as the container sees it.
	Dir string

	// Reason says what was wrong, in the words an operator acts on.
	Reason string
}

// Error implements the error interface.
func (e *WorkspaceUnfitError) Error() string {
	return ErrRunner.Error() + ": task " + e.TaskID + ": the workspace is not fit for the work: " +
		e.Repo + " (" + e.Dir + ") " + e.Reason
}

// Unwrap returns the sentinels for errors.Is support.
func (e *WorkspaceUnfitError) Unwrap() []error {
	return []error{ErrRunner, ErrWorkspaceUnfit}
}

// EscalatedError is the terminal error of a job the runner parked for a
// person. It fails the job, which is what an escalation is: the engine did
// not deliver the change and a human has been told why.
type EscalatedError struct {
	// TaskID is the parked task.
	TaskID string

	// Reason is what was posted to the issue.
	Reason string
}

// Error implements the error interface.
func (e *EscalatedError) Error() string {
	return ErrRunner.Error() + ": task " + e.TaskID + " escalated: " + e.Reason
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *EscalatedError) Unwrap() error { return ErrRunner }

// PublishCommandError reports a git command that RAN inside the worker's
// container and refused.
//
// THE OUTPUT IS SCRUBBED, NOT WITHHELD (#751). An error's string reaches every
// log, every wrapped chain, and — through this module's own surfacing path — a
// comment on a forge issue, and a push that prints a remote's rejection can
// print a token with it. That is why the output goes through the same
// redactSecrets every publishable reason goes through, bounded to a tail; it is
// not why an operator should have to exec into a container to learn that git
// could not find ssh. See diagnosticTail in public_reason.go.
type PublishCommandError struct {
	// TaskID is the attempt being published.
	TaskID string

	// Command is the git subcommand and its flags, which are configuration
	// and carry no credential value.
	Command string

	// ExitCode is what git exited with.
	ExitCode int

	// Output is the command's captured output, verbatim. Error() renders a
	// scrubbed tail of it; everything else that reads it must scrub it too.
	Output string
}

// Error implements the error interface. It names the command and the scrubbed
// tail of what the command said.
func (e *PublishCommandError) Error() string {
	msg := ErrRunner.Error() + ": task " + e.TaskID + ": git " + e.Command +
		" exited " + strconv.Itoa(e.ExitCode)
	if tail := diagnosticTail(e.Output); tail != "" {
		msg += ": " + tail
	}
	return msg
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *PublishCommandError) Unwrap() error { return ErrRunner }

// CheckoutCommandError reports one git command of the container's checkout
// that ran inside the worker's container and refused.
//
// Its output is SCRUBBED AND RENDERED, for the reason PublishCommandError
// states. A clone that fails against a remote can print whatever that remote
// chose to say, so what Error() renders is the redacted, bounded tail — and
// this is the error #751 was written against: `git clone … exited 128 (102
// bytes of output withheld)` withheld `sh: ssh: not found`, which was the
// entire diagnosis. The full output remains where it also belongs, in the
// job's audit trail as the checkout's evidence.
type CheckoutCommandError struct {
	// TaskID is the attempt whose checkout was being made.
	TaskID string

	// Command is the git subcommand and its flags, which are configuration
	// and carry no credential value.
	Command string

	// ExitCode is what git exited with.
	ExitCode int

	// Output is the command's captured output, verbatim. Error() renders a
	// scrubbed tail of it; everything else that reads it must scrub it too.
	Output string
}

// Error implements the error interface. It names the command and the scrubbed
// tail of what the command said.
func (e *CheckoutCommandError) Error() string {
	msg := ErrRunner.Error() + ": task " + e.TaskID + ": checkout: git " + e.Command +
		" exited " + strconv.Itoa(e.ExitCode)
	if tail := diagnosticTail(e.Output); tail != "" {
		msg += ": " + tail
	}
	return msg
}

// Unwrap returns the sentinels for errors.Is support.
//
// IT IS A WORKSPACE FAULT, and that is the whole of why the sentinel is here.
// Every git command this error can come from runs BEFORE the worker is
// prompted — the clone of the project, the clone of a context repository the
// project declared, the fetch, the branch — so nothing it reports is a
// judgement about the work. A clone of a declared context repository that the
// forge does not serve is the burn-in's own fault (go-quicbaas#908) and used to
// be charged against the task; it is an operator's to repair.
func (e *CheckoutCommandError) Unwrap() []error { return []error{ErrRunner, ErrWorkspaceUnfit} }

// ErrSessionContainerGone indicates a git command the runner asked a session's
// container to run, and the container was no longer there to run it in.
var ErrSessionContainerGone = errors.New("sdlc: the session's container is gone")

// SessionContainerGoneError reports a checkout or pre-flight command that never
// ran, because the container of the session it was sent to has stopped or no
// longer exists.
//
// IT IS NOT A CheckoutCommandError, and that distinction is the whole of why it
// exists. The container runtime's CLI exits non-zero when it refuses an exec,
// and reported as a git exit status that read `git clone … exited 128: Error
// response from daemon: container … is not running` — the shape of a clone
// the forge refused, when no git ran at all. A reading of exactly that log
// concluded a real credential fault was not real (go-quicbaas#932). So this
// names the SESSION and the CONTAINER, and carries the runtime's own refusal as
// its cause, rather than a command line.
//
// It is still a WORKSPACE FAULT for the runner: it happens before anything is
// prompted, and no retry of git in the same session can succeed, so it parks
// for an operator with no attempt charged — as a workspace whose host is gone
// already does (workspaceSpawnFault).
type SessionContainerGoneError struct {
	// TaskID is the attempt whose checkout was being made.
	TaskID string

	// SessionID is the session the command was sent to.
	SessionID string

	// ContainerID is the container the runtime reported gone.
	ContainerID string

	// Cause is the runtime's own report: a stopped container, or none at all.
	Cause error
}

// Error implements the error interface.
func (e *SessionContainerGoneError) Error() string {
	return ErrRunner.Error() + ": task " + e.TaskID + ": " + e.Subject()
}

// Subject names what happened without the attempt: the session, its container,
// and the runtime's refusal. It is what the job's evidence records in place of
// a git command that never ran.
func (e *SessionContainerGoneError) Subject() string {
	container := e.ContainerID
	if container == "" {
		container = "(unnamed)"
	}
	msg := "session " + e.SessionID + ": container " + container + " is gone, so no git ran"
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the sentinels and the runtime's cause for errors.Is/As support.
func (e *SessionContainerGoneError) Unwrap() []error {
	errs := []error{ErrRunner, ErrWorkspaceUnfit, ErrSessionContainerGone}
	if e.Cause != nil {
		errs = append(errs, e.Cause)
	}
	return errs
}

// CheckoutHeadMismatchError reports a checkout that was pinned to one commit
// and ended on another.
//
// IT IS THE FAIL-CLOSED HALF OF PINNING. A caller pins because it intends to
// state, afterwards, which tree was read — a review verdict, a commit status,
// a signature. If HEAD is not the pinned commit then every such statement
// would be about a tree nothing inspected, so the attempt stops here instead,
// with both commits named so a person can see which push moved underneath it.
type CheckoutHeadMismatchError struct {
	// TaskID is the attempt whose checkout was being made.
	TaskID string

	// Want is the commit the plan pinned the checkout to.
	Want string

	// Got is the commit HEAD actually resolved to. Empty means the checkout
	// answered with nothing at all, which is the same refusal.
	Got string
}

// Error implements the error interface.
func (e *CheckoutHeadMismatchError) Error() string {
	got := e.Got
	if got == "" {
		got = "nothing"
	}
	return ErrRunner.Error() + ": task " + e.TaskID + ": checkout: HEAD is " + got +
		", not the pinned " + e.Want + "; the branch moved and this tree is not the one to judge"
}

// Unwrap returns the sentinels for errors.Is support.
//
// A WORKSPACE FAULT for the same reason the command failure is: the checkout
// could not be put on the tree the caller meant to act on, and that happened
// before anything was prompted. The author force-pushing over a captured
// commit is not the reviewed change's fault, and charging it would spend an
// attempt on a race.
func (e *CheckoutHeadMismatchError) Unwrap() []error {
	return []error{ErrRunner, ErrWorkspaceUnfit}
}

// WorkerNotContainerizedError reports a worker session that is a host process
// rather than a container.
//
// It is a REFUSAL at spawn, not a condition discovered at publish time. The
// delivery's commit, its signature and its push all happen inside the
// worker's container; a session with no container has nowhere to do them, and
// doing them on the daemon instead is the exact thing the container exists to
// prevent.
type WorkerNotContainerizedError struct {
	// TaskID is the task the attempt is for.
	TaskID string

	// SessionID is the session that came back without a container.
	SessionID string
}

// Error implements the error interface.
func (e *WorkerNotContainerizedError) Error() string {
	return ErrRunner.Error() + ": task " + e.TaskID + ": worker session " + e.SessionID +
		" runs no container; the delivery is committed, signed and pushed inside the worker's container or not at all"
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *WorkerNotContainerizedError) Unwrap() error { return ErrRunner }

// SigningSessionError reports an ssh agent that came back unusable: no
// session, no socket to mount, or — for a delivery scope — no commit signing
// key.
//
// It names the SCOPE because the two scopes fail for different reasons and are
// fixed in different places: a checkout scope with nothing to serve is a
// project with no access key (git.ssh_key, or git.signing.key standing in for
// it), and a delivery scope with no signing key is a project whose signing
// policy is on and whose key could not be resolved.
type SigningSessionError struct {
	// Scope is what the agent was asked to serve.
	Scope SigningScope

	// Message says what came back instead.
	Message string
}

// Error implements the error interface.
func (e *SigningSessionError) Error() string {
	return ErrRunner.Error() + ": the " + e.Scope.String() + " ssh agent is unusable: " + e.Message
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *SigningSessionError) Unwrap() error { return ErrRunner }

// SigningSocketPathError reports a signing-agent socket whose absolute path
// cannot be bound.
//
// A unix socket address is a fixed-size kernel field, so a workspace root
// nested deeply enough silently makes signing impossible. Saying so with the
// path and the limit is the difference between a configuration an operator
// can fix and a listen error with no subject.
type SigningSocketPathError struct {
	// Path is the socket the agent would have bound.
	Path string

	// Limit is the longest path this platform accepts.
	Limit int
}

// Error implements the error interface.
func (e *SigningSocketPathError) Error() string {
	return ErrRunner.Error() + ": the signing agent's socket path is " + strconv.Itoa(len(e.Path)) +
		" bytes and the limit is " + strconv.Itoa(e.Limit) +
		"; the project's workspace root is too deeply nested to hold one: " + e.Path
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *SigningSocketPathError) Unwrap() error { return ErrRunner }

// NoPublishedHeadError reports a delivery asked to become reviewable before
// anything was published for it.
//
// The commit and the push happen in the worker's container and record the
// head on the Delivery; a forge write that ran without one would open a pull
// request against a branch the remote has never seen.
type NoPublishedHeadError struct {
	// TaskID is the attempt.
	TaskID string
}

// Error implements the error interface.
func (e *NoPublishedHeadError) Error() string {
	return ErrRunner.Error() + ": task " + e.TaskID +
		": no head is recorded for this attempt; the container publishes before the forge is written"
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *NoPublishedHeadError) Unwrap() error { return ErrRunner }

// VerificationNotContainerizedError reports a verification command asked to
// run for a job that spawned no containerized worker session.
//
// It is a REFUSAL, not a reason to run it somewhere else. A binding's
// verification commands are a tenant repository's build and tests; running
// them on the daemon would put arbitrary tenant code on the daemon host, and
// would judge the work against an environment the worker never saw. The
// spawn already refuses a worker with no container
// (WorkerNotContainerizedError); this is the same rule where the command
// would have run.
type VerificationNotContainerizedError struct {
	// TaskID is the attempt whose work was to be verified.
	TaskID string

	// Criterion is the verification command that was refused. The command
	// itself stays off the message: it is tenant data, and this error
	// reaches logs and forge comments.
	Criterion string
}

// Error implements the error interface.
func (e *VerificationNotContainerizedError) Error() string {
	return ErrRunner.Error() + ": task " + e.TaskID + ": criterion " + e.Criterion +
		" has no worker container to run in; verification runs where the work is or not at all"
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *VerificationNotContainerizedError) Unwrap() error { return ErrRunner }

// MergeResultConflictError reports that the branch could not be merged with
// its base, so there is no merge result for verification to judge.
//
// IT IS A REFUSAL, NOT A VERIFICATION FAILURE. A verification failure says
// the work is wrong and sends the worker a round of feedback about its own
// commands; a branch that will not merge says nothing about the work at all,
// and the only thing that resolves it is the worker's hands on the branch.
// Reporting it as a failed build would send the worker looking for a defect
// that is not there.
//
// THE PATHS ARE THE POINT, AND THEY ARE ALSO WHAT MAKES IT A CONFLICT.
// "merge conflict" with no path is a sentence a person has to reproduce the
// merge to act on; the paths git left unmerged are what says where the work
// is. They are equally what tells a conflict apart from a merge that failed
// for a reason having nothing to do with the branch — a missing worktree, a
// git configuration the image refuses, a full disk — which is a
// PublishCommandError and not something the worker can reconcile. The runner
// therefore raises this type only when git NAMED at least one unmerged path.
type MergeResultConflictError struct {
	// TaskID is the attempt whose work was to be verified.
	TaskID string

	// Branch is the attempt's branch.
	Branch string

	// Base is the ref that would not merge into it, as git names it.
	Base string

	// Paths are the files git left unmerged. The runner raises this error
	// only when git named at least one, so it is never empty from that path;
	// Error() stays defensive about it for a value built anywhere else.
	Paths []string

	// Output is what the merge said, verbatim. Error() renders a scrubbed
	// tail of it; everything else that reads it must scrub it too.
	Output string

	// ExitCode is git's exit status for the merge that conflicted, as the
	// run summary reports it. Error() does not render it.
	ExitCode int
}

// Error implements the error interface. It names the branch, the base and the
// conflicting paths, and falls back to the scrubbed tail of what git said when
// git named no path.
func (e *MergeResultConflictError) Error() string {
	msg := ErrRunner.Error() + ": task " + e.TaskID + ": branch " + e.Branch +
		" does not merge with " + e.Base + ", so there is no merge result to verify"
	if len(e.Paths) > 0 {
		msg += ": conflicting paths: " + strings.Join(e.Paths, ", ")
	} else if tail := diagnosticTail(e.Output); tail != "" {
		msg += ": " + tail
	}
	return msg
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *MergeResultConflictError) Unwrap() error { return ErrRunner }

// ReviewArtifactError reports review rounds that could not be encoded for
// publication as a Task artifact.
//
// It FAILS THE HOOK rather than being logged past: the job page reads the
// review rounds only from the artifact, so a publication that dropped them
// would leave a merged run looking unreviewed.
type ReviewArtifactError struct {
	// TaskID is the attempt whose reviews were being published.
	TaskID string

	// Cause is what the encoder refused.
	Cause error
}

// Error implements the error interface.
func (e *ReviewArtifactError) Error() string {
	msg := ErrRunner.Error() + ": task " + e.TaskID + ": the review rounds could not be encoded for publication"
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the sentinel and the cause for errors.Is/As support.
func (e *ReviewArtifactError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrRunner}
	}
	return []error{ErrRunner, e.Cause}
}

// ErrTaskHeldForLead is the sentinel TaskHeldForLeadError unwraps to.
var ErrTaskHeldForLead = errors.New("sdlc: the issue is held for the lead")

// TaskHeldForLeadError refuses to return a parked task to the factory's
// queue because its issue carries the hold label: the issue is the lead's to
// deliver, whatever ruling or condition would otherwise release it.
type TaskHeldForLeadError struct {
	TaskID string
	Issue  int
	Label  string
}

// Error implements error.
func (e *TaskHeldForLeadError) Error() string {
	return "sdlc: task " + e.TaskID + " stays blocked: issue #" + strconv.Itoa(e.Issue) +
		" carries " + e.Label + ", so the lead delivers it and the factory does not readmit it"
}

// Unwrap returns ErrTaskHeldForLead.
func (e *TaskHeldForLeadError) Unwrap() error { return ErrTaskHeldForLead }

// RulerNotCollaboratorError reports a binding ruler the bound repository
// grants no access to: neither its owner nor a collaborator.
type RulerNotCollaboratorError struct {
	Login string
}

// Error implements the error interface.
func (e *RulerNotCollaboratorError) Error() string {
	return "sdlc: invalid rulers: " + strconv.Quote(e.Login) +
		" is neither the repository's owner nor one of its collaborators"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *RulerNotCollaboratorError) Unwrap() error { return ErrInvalidInput }

// AuditUnavailableError reports an operator write refused because no audit
// sink is wired to record it. It unwraps to ErrUnavailable: the verb exists,
// and this node cannot perform it accountably.
type AuditUnavailableError struct {
	Operation string
}

// Error implements the error interface.
func (e *AuditUnavailableError) Error() string {
	return "sdlc: " + e.Operation + " refused: no audit sink is wired to record it"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *AuditUnavailableError) Unwrap() error { return ErrUnavailable }
