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
	"errors"
	"strconv"
	"strings"
	"time"
)

// =============================================================================
// The step after a merge
// =============================================================================

// ErrLostWorkFound indicates a merge that does not hold everything its branch
// held.
var ErrLostWorkFound = errors.New("sdlc: a merge does not hold all the work of its branch")

// LostWorkFoundError reports the finds of the lost-work check on one merged
// pull request. Its branch is kept.
type LostWorkFoundError struct {
	// Branch is the source branch that was kept.
	Branch string

	// Finds are the paths the merge commit does not hold as the branch left
	// them.
	Finds []LostWork
}

// Error implements the error interface.
func (e *LostWorkFoundError) Error() string {
	return ErrLostWorkFound.Error() + ": " + strconv.Itoa(len(e.Finds)) + " path(s) of " + e.Branch + ", which is kept"
}

// Unwrap returns the sentinel for errors.Is support.
func (e *LostWorkFoundError) Unwrap() error { return ErrLostWorkFound }

// MergeAfterError is the failure of the step after a merge on one pull
// request. Its record is kept, so the next pass tries again.
type MergeAfterError struct {
	// Subject names the pull request, as owner/repo#number.
	Subject string

	// Cause is what stopped it.
	Cause error
}

// Error implements the error interface.
func (e *MergeAfterError) Error() string {
	return "sdlc: after the merge of " + e.Subject + ": " + e.Cause.Error()
}

// Unwrap returns the cause for errors.Is and errors.As support.
func (e *MergeAfterError) Unwrap() error { return e.Cause }

// MergeAfterStore is what the step after a merge keeps its state in. *Store
// satisfies it.
type MergeAfterStore interface {
	MainHealthStore

	// ListMergeRecords returns every record of the project, armed or not.
	ListMergeRecords(ctx context.Context, tenantID, projectID string) ([]*MergeRecord, error)

	// DeleteMergeRecord removes the record as it was read, and refuses one
	// written since with a VersionConflictError.
	DeleteMergeRecord(ctx context.Context, tenantID string, record *MergeRecord) error
}

var _ MergeAfterStore = (*Store)(nil)

// MergeAfterStep does what is left to do once the forge merged a pull request
// the factory armed (plan #2364, SF-MR-03, SF-MR-05, SF-MR-06), for one
// project.
type MergeAfterStep struct {
	TenantID string
	Binding  *ProjectBinding
	Forge    ForgeBackend
	Store    MergeAfterStore

	// DefaultBranch is the project's default branch, as RecordMainHealth
	// takes it; blank is FallbackDefaultBranch.
	DefaultBranch string

	// Now is the clock the head of main is recorded with; nil takes time.Now.
	Now func() time.Time
}

// validate refuses a step that lacks a collaborator.
func (s MergeAfterStep) validate() error {
	switch {
	case s.Binding == nil:
		return &InvalidInputError{Field: "binding", Message: "the step after a merge needs a project binding"}
	case s.Forge == nil:
		return &InvalidInputError{Field: "forge", Message: "the step after a merge needs a forge"}
	case s.Store == nil:
		return &InvalidInputError{Field: "store", Message: "the step after a merge needs the merge records"}
	}
	return nil
}

// Run goes over the project's merge records once and returns the numbers of
// the pull requests it finished with, whose records are gone.
//
// An open pull request is left alone, and one closed without a merge only
// loses its record. For a merged one, in this order: the head of main is
// recorded, the lost-work check decides on the branch, the issues it closes
// are confirmed closed, their claim is released, and the record is deleted.
//
// EVERY ACT READS THE FORGE FIRST, and the record goes last, so a pass that
// stopped anywhere is finished by the next one and a repeated act changes
// nothing. A pull request that fails keeps its record; the others are still
// visited, and the errors are joined, each a MergeAfterError.
func (s MergeAfterStep) Run(ctx context.Context) ([]int, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	records, err := s.Store.ListMergeRecords(ctx, s.TenantID, s.Binding.ProjectID)
	if err != nil {
		return nil, err
	}
	var finished []int
	var errs []error
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		done, err := s.settle(ctx, record)
		if err != nil {
			subject := s.Binding.Repo().String() + "#" + strconv.Itoa(record.Number)
			errs = append(errs, &MergeAfterError{Subject: subject, Cause: err})
		}
		if done {
			finished = append(finished, record.Number)
		}
	}
	return finished, errors.Join(errs...)
}

// settle does the step for one record, and reports whether the record is gone.
func (s MergeAfterStep) settle(ctx context.Context, record *MergeRecord) (bool, error) {
	pull, err := s.Forge.GetPullRequest(ctx, s.Binding.Repo(), record.Number)
	switch {
	case err != nil:
		return false, err
	case pull == nil:
		return false, &IncompleteResponseError{Op: "GetPullRequest", Missing: "pull request"}
	case pull.Merged:
		if err := s.afterMerge(ctx, pull); err != nil {
			return false, err
		}
	case !strings.EqualFold(pull.State, "closed"):
		return false, nil
	}
	err = s.Store.DeleteMergeRecord(ctx, s.TenantID, record)
	var conflict *VersionConflictError
	if errors.As(err, &conflict) {
		// The record was written since it was read. The newer one is for the
		// next pass.
		return false, nil
	}
	return err == nil, err
}

// afterMerge does the acts a merged pull request leaves, in their order. One
// that fails stops those after it.
func (s MergeAfterStep) afterMerge(ctx context.Context, pull *ForgePullRequest) error {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	if _, err := RecordMainHealth(ctx, s.TenantID, s.Forge, s.Store, s.Binding, s.DefaultBranch, now().UTC()); err != nil {
		return err
	}
	if err := s.settleBranch(ctx, pull); err != nil {
		return err
	}
	return s.settleIssues(ctx, pull)
}

// =============================================================================
// The branch
// =============================================================================

// settleBranch deletes the merged branch when the lost-work check finds
// nothing. A find is reported on the pull request and returned as a
// LostWorkFoundError, and an error of the check is returned as it is; both
// keep the branch.
//
// A branch that is not the step's to delete is not checked: one in a fork, one
// that is gone, and one that has moved past the merged head. CheckLostWork
// answers each of them with an error on every pass, and the record would
// never end.
func (s MergeAfterStep) settleBranch(ctx context.Context, pull *ForgePullRequest) error {
	repo := s.Binding.Repo()
	if !sameRepo(pull.HeadRepo, repo) {
		return nil
	}
	// With no head named there is nothing to compare, and the check says so.
	if pull.HeadRef != "" && pull.HeadSHA != "" {
		branch, err := s.Forge.GetBranch(ctx, repo, pull.HeadRef)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if branch == nil {
			return &IncompleteResponseError{Op: "GetBranch", Missing: "branch"}
		}
		if branch.SHA != pull.HeadSHA {
			return nil
		}
	}
	finds, err := CheckLostWork(ctx, s.Forge, repo, pull)
	if err != nil {
		return err
	}
	if len(finds) > 0 {
		return errors.Join(&LostWorkFoundError{Branch: pull.HeadRef, Finds: finds}, s.reportLostWork(ctx, pull, finds))
	}
	return deleteMergedSource(ctx, s.Forge, repo, pull, MergeSpec{ExpectSourceDeleted: true})
}

// lostWorkMarker tags the comment reportLostWork leaves on a pull request, so
// a later pass finds it and does not post again.
const lostWorkMarker = "quicbaas-sdlc:lost-work"

// lostWorkListingBytes bounds the paths named in that comment, well below the
// length at which a forge refuses one.
const lostWorkListingBytes = 16 << 10

// reportLostWork comments the finds on the pull request, once.
func (s MergeAfterStep) reportLostWork(ctx context.Context, pull *ForgePullRequest, finds []LostWork) error {
	repo := s.Binding.Repo()
	comments, err := s.Forge.ListPullRequestComments(ctx, repo, pull.Number)
	if err != nil {
		return err
	}
	for _, comment := range comments {
		if strings.Contains(comment.Body, lostWorkMarker) {
			return nil
		}
	}
	_, err = s.Forge.CommentOnPullRequest(ctx, repo, pull.Number, lostWorkComment(pull, finds))
	return err
}

// lostWorkComment renders the finds. Paths are quoted inside a code block: the
// branch's author chose them, and they must not be read as markup.
func lostWorkComment(pull *ForgePullRequest, finds []LostWork) string {
	var b strings.Builder
	b.WriteString("<!-- " + lostWorkMarker + " -->\n")
	b.WriteString("The merge commit " + shortSHA(pull.MergeSHA) + " does not hold everything this pull request's branch held at " +
		shortSHA(pull.HeadSHA) + ". The branch is kept.\n\n```text\n")
	listed := 0
	for _, find := range finds {
		line := string(find.Kind) + " " + strconv.Quote(find.Path) + "\n"
		if b.Len()+len(line) > lostWorkListingBytes {
			break
		}
		b.WriteString(line)
		listed++
	}
	b.WriteString("```\n")
	if rest := len(finds) - listed; rest > 0 {
		b.WriteString("\n" + strconv.Itoa(rest) + " more path(s) are not listed.\n")
	}
	b.WriteString("\nA path that another pull request also changed is listed too. Once nothing is missing, delete the branch: " +
		"the issues are then closed and released.\n")
	return b.String()
}

// =============================================================================
// The issues and their claim
// =============================================================================

// settleIssues confirms that every issue the pull request closes is closed,
// closing with a comment any the forge left open, and then releases the claim
// by moving each to the binding's merged label. While one of them is not
// closed, all keep the claim.
func (s MergeAfterStep) settleIssues(ctx context.Context, pull *ForgePullRequest) error {
	repo := s.Binding.Repo()
	webURL := repoURLOfPull(pull.URL, pull.Number)
	var closed []*ForgeIssue
	var errs []error
	for _, number := range ClosingIssueNumbers(repo, webURL, pull.Title+"\n"+pull.Body) {
		issue, err := s.confirmClosed(ctx, pull, number)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if issue != nil {
			closed = append(closed, issue)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	for _, issue := range closed {
		if err := moveIssueLabels(ctx, s.Forge, repo, s.Binding, issue, LabelMerged); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// confirmClosed returns the issue once it reads closed, closing it if it is
// open. It is nil for a number that is a pull request: GitHub and Gitea number
// both in one sequence, and a closing keyword never closes a pull request.
func (s MergeAfterStep) confirmClosed(ctx context.Context, pull *ForgePullRequest, number int) (*ForgeIssue, error) {
	repo := s.Binding.Repo()
	issue, err := s.readIssue(ctx, number)
	if err != nil {
		return nil, err
	}
	if repoURLOfPull(issue.URL, number) != "" {
		return nil, nil
	}
	if strings.EqualFold(issue.State, "closed") {
		return issue, nil
	}
	if err := confirmIssuesClosed(ctx, s.Forge, repo, []int{number}, pull.Number, pull.MergeSHA); err != nil {
		return nil, err
	}
	if issue, err = s.readIssue(ctx, number); err != nil {
		return nil, err
	}
	if !strings.EqualFold(issue.State, "closed") {
		return nil, &ForgeWriteNotAppliedError{
			Type: s.Forge.Type(), Operation: "CloseIssue", Subject: IssueRefString(repo, number),
			Want: "closed", Got: issue.State,
		}
	}
	return issue, nil
}

// readIssue reads one issue, and refuses an answer that carries none.
func (s MergeAfterStep) readIssue(ctx context.Context, number int) (*ForgeIssue, error) {
	issue, err := s.Forge.GetIssue(ctx, s.Binding.Repo(), number)
	if err != nil {
		return nil, err
	}
	if issue == nil {
		return nil, &IncompleteResponseError{Op: "GetIssue", Missing: "issue"}
	}
	return issue, nil
}

// repoURLOfPull is the repository's web address read off the address of pull
// request number, in the form repoWebURL reads off an issue's. Empty when
// address is not that of a pull request.
func repoURLOfPull(address string, number int) string {
	for _, kind := range []string{"/pull/", "/pulls/", "/merge_requests/"} {
		if prefix, ok := strings.CutSuffix(strings.TrimSpace(address), kind+strconv.Itoa(number)); ok {
			return prefix
		}
	}
	return ""
}
