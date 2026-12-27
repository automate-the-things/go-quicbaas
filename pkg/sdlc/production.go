package sdlc

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The production step.
//
// Under the production autonomy tier the job does not end at the merge: it
// waits, in a state of its own, until a ruler authorizes THE COMMIT THAT WAS
// MERGED, and it records that authorization. It deploys nothing.
//
// THE REQUEST COMES FIRST AND THE ANSWER IS READ AFTER IT. The step posts one
// comment naming the merged commit and the exact line that authorizes it, and
// only a comment later than that one can answer. A fast-forward merge lands a
// commit whose name was known before the merge, so naming the commit alone
// would not prove the ruler had seen it land.
//
// NOTHING BUT THAT COMMENT ENDS THE WAIT WITH AN AUTHORIZATION. A forge or a
// store that cannot be read leaves the step waiting.

// JobStateProduction is the wait for a ruler to authorize the merged commit.
// It holds no worker and spends no slot, and a job interrupted in it resumes
// in it.
const JobStateProduction orchestration.JobState = "production"

const (
	// productionRequestMarker tags the comment that asks for the
	// authorization. It carries factoryCommentMarker, so the request's own
	// example line is never read as an answer (isRuling).
	productionRequestMarker = factoryCommentMarker + "production-request"

	// productionVerb is the two words an authorizing line opens with; the
	// full merged commit follows them.
	productionVerb = "authorize production"

	// auditProductionWait is the audit event of a round of the wait that
	// could not be judged.
	auditProductionWait = "sdlc:production_wait"
)

// ProductionRecord is the production step's durable half: what was asked for,
// and the ruler's answer.
type ProductionRecord struct {
	// Commit is the merged commit the authorization is for, as the forge
	// reports it.
	Commit string `json:"commit"`

	// RequestCommentID and RequestedAt identify the comment that asked. Only
	// a later comment can authorize.
	RequestCommentID int64     `json:"request_comment_id"`
	RequestedAt      time.Time `json:"requested_at"`

	// Authorization is the ruler's answer, nil while the step waits.
	Authorization *ProductionAuthorization `json:"authorization,omitempty"`
}

// ProductionAuthorization is one ruler's authorization of the record's commit.
type ProductionAuthorization struct {
	Ruler     string    `json:"ruler"`
	CommentID int64     `json:"comment_id"`
	At        time.Time `json:"at"`
}

// authorizationIn returns the first comment that authorizes the record's
// commit: a ruler's own words, later than the request, with a whole line that
// names the commit in full.
func (r *ProductionRecord) authorizationIn(comments []ForgeComment, rulers map[string]struct{}) *ProductionAuthorization {
	for _, comment := range comments {
		if comment.ID <= r.RequestCommentID || comment.Created.Before(r.RequestedAt) {
			continue
		}
		if isRuling(comment, rulers) && authorizesCommit(comment.Body, r.Commit) {
			return &ProductionAuthorization{
				Ruler: comment.Author, CommentID: comment.ID, At: comment.Created.UTC(),
			}
		}
	}
	return nil
}

// authorizesCommit reports whether a line of body is the authorizing line for
// commit and nothing else. A quoted line opens with its quote mark, so a
// person answering the request by quoting it has not authorized anything.
func authorizesCommit(body, commit string) bool {
	if commit == "" {
		return false
	}
	want := productionVerb + " " + commit
	for _, line := range strings.Split(body, "\n") {
		if strings.EqualFold(strings.Join(strings.Fields(line), " "), want) {
			return true
		}
	}
	return false
}

// productionRequestComment asks for the authorization of commit.
func productionRequestComment(pr int, commit string) string {
	return productionRequestMarker + " pr=" + strconv.Itoa(pr) + " commit=" + commit + " -->\n" +
		"The change landed in #" + strconv.Itoa(pr) + " and waits for an authorization for production.\n\n" +
		"To authorize this commit, a ruler of the project comments on this issue with this line:\n\n" +
		"```\n" + productionVerb + " " + commit + "\n```\n"
}

// production waits for the authorization of the merged commit.
//
// It is not run as a lifecycle stage: a stage is bounded by the operator's
// stage timeout, and this wait lasts as long as a person takes. It ends with
// the job, or when the task is withdrawn from the attempt.
func (s *runnerRun) production(ctx context.Context) (orchestration.JobState, error) {
	if s.sessionID != "" {
		s.job.Audit(auditWorkerReleased, "session="+s.sessionID+" round="+strconv.Itoa(s.job.Iteration()))
		s.closeWorker(ctx)
	}
	interval := reviewPollInterval(s.job.Workflow)
	reported := ""
	for {
		done, err := s.productionRound(ctx)
		switch {
		case ctx.Err() != nil:
			return "", ctx.Err()
		case productionWaitOver(err):
			return "", err
		case done:
			return orchestration.JobStateCleanup, nil
		case err != nil && err.Error() != reported:
			// Once per fault, not once per poll: the wait can last days.
			reported = err.Error()
			s.job.Audit(auditProductionWait, "still waiting: "+reported)
		case err == nil:
			reported = ""
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
}

// productionWaitOver reports whether err means the task is no longer this
// attempt's, which ends the wait. Any other error is one a later round may not
// meet.
func productionWaitOver(err error) bool {
	return errors.Is(err, ErrAttemptWithdrawn) || errors.Is(err, orchestration.ErrTaskNotFound)
}

// productionRound reads the records and the forge once. It reports true when
// the step has nothing left to wait for.
func (s *runnerRun) productionRound(ctx context.Context) (bool, error) {
	hooks := s.runner.hooks
	if err := hooks.admitAttempt(ctx, s.job.TenantID, s.taskID(), s.job.JobID); err != nil {
		return false, err
	}
	// Re-read on every round, so a login that stopped being a ruler during
	// the wait authorizes nothing.
	if err := s.resolve(ctx); err != nil {
		return false, err
	}
	if err := s.loadDelivery(ctx); err != nil {
		return false, err
	}
	if s.delivery.Production != nil && s.delivery.Production.Authorization != nil {
		return true, nil
	}
	if s.attempt.binding.Autonomy != AutonomyProduction {
		s.job.Audit(auditProductionWait, "ended without an authorization: the binding no longer names the production tier")
		return true, nil
	}
	if err := s.requestProduction(ctx); err != nil {
		return false, err
	}
	comments, err := s.attempt.forge.ListIssueComments(ctx, s.attempt.repo, s.attempt.issue)
	if err != nil {
		return false, err
	}
	rulers := rulerSet(s.attempt.binding, s.runner.rulers.For(s.job.TenantID))
	authorization := s.delivery.Production.authorizationIn(comments, rulers)
	if authorization == nil {
		return false, nil
	}
	if err := hooks.updateDelivery(ctx, s.job.Context(), s.delivery, func(d *Delivery) {
		if d.Production != nil {
			d.Production.Authorization = authorization
		}
	}); err != nil {
		return false, err
	}
	if s.delivery.Production == nil {
		// The delivery was replaced between the read and the write, so
		// nothing was recorded.
		return false, nil
	}
	s.job.Audit("sdlc:post_merge_step", "kind="+string(StepProduction)+" commit="+s.delivery.Production.Commit+
		" ruler="+authorization.Ruler+" comment="+strconv.FormatInt(authorization.CommentID, 10))
	return true, nil
}

// requestProduction asks for the authorization once and records what was
// asked.
//
// The request is held on the run until it is recorded, so a store that refuses
// the write does not make the next round ask again. A process that dies
// between the two asks a second time, and only an answer to the second request
// counts.
func (s *runnerRun) requestProduction(ctx context.Context) error {
	if s.delivery.Production != nil {
		return nil
	}
	if s.productionRequest == nil {
		number := s.delivery.PullRequest.Number
		pr, err := s.attempt.forge.GetPullRequest(ctx, s.attempt.repo, number)
		if err != nil {
			return err
		}
		if pr == nil || !pr.Merged || pr.MergeSHA == "" {
			return &InvalidInputError{
				Field:   "pull_request",
				Message: "the forge names no merged commit for " + s.delivery.Subject(s.attempt.repo) + " yet",
			}
		}
		comment, err := s.attempt.forge.CommentOnIssue(ctx, s.attempt.repo, s.attempt.issue,
			productionRequestComment(number, pr.MergeSHA))
		if err != nil {
			return err
		}
		if comment == nil || comment.ID <= 0 {
			return &ForgeWriteNotAppliedError{
				Type: s.attempt.forge.Type(), Operation: "CommentOnIssue",
				Subject: IssueRefString(s.attempt.repo, s.attempt.issue),
			}
		}
		s.productionRequest = &ProductionRecord{
			Commit: pr.MergeSHA, RequestCommentID: comment.ID, RequestedAt: comment.Created.UTC(),
		}
	}
	return s.runner.hooks.updateDelivery(ctx, s.job.Context(), s.delivery, func(d *Delivery) {
		record := *s.productionRequest
		d.Production = &record
	})
}
