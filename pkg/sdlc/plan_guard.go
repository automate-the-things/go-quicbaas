package sdlc

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// AN EPIC BRANCH COMMITS ITS PLAN FIRST.
//
// Under the ai-native profile an epic is built from a plan the reviewer can
// hold the change against, so the first commit of an epic branch past its base
// carries docs/plans/<epic>.md. The check runs beside the diff guard and pins
// its range the same way (diff_guard.go): the base the daemon fetched, the
// head the daemon published, and git reading nothing the worker can rewrite.

// epicLabel is the forge label that makes an issue an epic. The branch name
// alone does not tell an epic from a task.
const epicLabel = "epic"

// PlanPath is the repository path of an epic's plan.
func PlanPath(epic int) string {
	return "docs/plans/" + strconv.Itoa(epic) + ".md"
}

// planCommitsCommand is the shell line that lists the branch's own commits,
// oldest first, on the first-parent line. The first is taken from the listing:
// git applies --max-count before --reverse, so it would answer the newest.
func planCommitsCommand(baseCommit, headCommit string) string {
	return diffGuardGitEnv + "git --no-replace-objects rev-list --first-parent --reverse " + baseCommit + ".." + headCommit
}

// planChangedCommand is the shell line that prints planPath when the commit
// adds or changes it, against its first parent (or against nothing, for a root
// commit). A commit that deletes the path prints nothing.
func planChangedCommand(commit, planPath string) string {
	return diffGuardGitEnv + "git --no-replace-objects diff-tree --root --no-commit-id -r --no-renames" +
		" --diff-merges=first-parent --diff-filter=d --name-only " + commit + " -- " + planPath
}

// CheckPlanFirst holds the first commit between baseCommit and headCommit, in
// workDir, to carrying the epic's plan, and answers a *PlanNotFirstError when
// it does not. Both are commit IDs the daemon resolved itself; a ref name is
// refused. A git command that fails is an error, never a pass.
func CheckPlanFirst(exec sessionExecFunc, workDir, baseCommit, headCommit string, epic int) error {
	if epic <= 0 {
		return &InvalidInputError{Field: "epic", Message: "the epic issue number must be positive"}
	}
	if !diffGuardCommit.MatchString(baseCommit) {
		return &InvalidInputError{Field: "base", Message: "the base commit is not one the plan guard runs against"}
	}
	if !diffGuardCommit.MatchString(headCommit) || headCommit == "HEAD" {
		return &InvalidInputError{Field: "head", Message: "the head commit is not one the plan guard runs against"}
	}
	run := func(line string) (string, error) {
		result, err := exec(&orchestration.ExecSpec{Cmd: []string{verificationShell, "-c", line}, WorkDir: workDir})
		if err != nil {
			return "", err
		}
		if result == nil {
			return "", fmt.Errorf("%q returned no result", line)
		}
		if result.ExitCode != 0 {
			return "", fmt.Errorf("git exited %d: %s", result.ExitCode, diagnosticTail(result.Stderr))
		}
		return strings.TrimSpace(result.Stdout), nil
	}

	path := PlanPath(epic)
	commits, err := run(planCommitsCommand(baseCommit, headCommit))
	if err != nil {
		return fmt.Errorf("the plan guard could not list the branch's commits: %w", err)
	}
	if commits == "" {
		return &PlanNotFirstError{Epic: epic, Path: path}
	}
	first, _, _ := strings.Cut(commits, "\n")
	first = strings.TrimSpace(first)
	if !diffGuardCommit.MatchString(first) {
		return fmt.Errorf("the plan guard could not list the branch's commits: git answered %q", diagnosticTail(first))
	}
	changed, err := run(planChangedCommand(first, path))
	if err != nil {
		return fmt.Errorf("the plan guard could not read the branch's first commit: %w", err)
	}
	// The pathspec also matches files under a directory of the plan's name.
	if changed != path {
		return &PlanNotFirstError{Epic: epic, Path: path, Commit: first}
	}
	return nil
}

// guardChain runs the validating phase's guards that follow guardPushedDiff,
// in order: the plan of an epic branch, the locked tests, the format commands
// and the lint commands. done reports whether one of them decided the state,
// and the guards after that one do not run; when it is false validation goes
// on.
func (s *runnerRun) guardChain(ctx context.Context) (state orchestration.JobState, done bool, err error) {
	if state, done, err := s.guardPlanFirst(ctx); done {
		return state, true, err
	}
	// THE BINDING'S HOOK SETTINGS ARE PROVED HERE, not trusted to the worker
	// image: each check only adds a refusal, and an empty setting runs nothing.
	if state, done, err := s.guardLockedTests(ctx); done {
		return state, true, err
	}
	if state, done, err := s.checkFormat(ctx); done {
		return state, true, err
	}
	return s.checkLint(ctx)
}

// guardPlanFirst runs CheckPlanFirst for the validating phase. done reports
// whether it decided the state; when it is false the branch carries its plan
// first, or is no epic branch of an ai-native project, and validation goes on.
// It runs after guardPushedDiff, which refuses a base branch name no command
// may carry.
func (s *runnerRun) guardPlanFirst(ctx context.Context) (state orchestration.JobState, done bool, err error) {
	if s.attempt.binding.Profile != ProfileAINative {
		return "", false, nil
	}
	if s.delivery == nil {
		if err := s.loadDelivery(ctx); err != nil {
			return "", true, err
		}
	}
	if s.sessionID == "" || s.containerDir == "" || s.delivery == nil {
		return "", true, &DiffGuardNoCheckoutError{TaskID: s.taskID()}
	}
	number, ok := issueBranchNumber(s.delivery.Branch)
	if !ok {
		return "", false, nil
	}
	issue, err := s.attempt.forge.GetIssue(ctx, s.attempt.repo, number)
	if err == nil && issue == nil {
		err = &NotFoundError{Entity: "issue", TenantID: s.job.Context().TenantID, ID: IssueRefString(s.attempt.repo, number)}
	}
	if err != nil {
		s.job.Audit(auditVerification, "plan guard: failed: the branch's issue could not be read: "+err.Error())
		return "", true, err
	}
	if !(IssueRef{Number: number, Labels: issue.Labels}).HasLabel(epicLabel) {
		return "", false, nil
	}
	head := s.delivery.HeadSHA
	if head == "" {
		if head, err = s.publisher(ctx).Head(s.publishPlan()); err != nil {
			s.job.Audit(auditVerification, "plan guard: failed: the published head could not be read: "+err.Error())
			return "", true, err
		}
	}
	base, err := s.publisher(ctx).FetchBase(s.publishPlan())
	if err != nil {
		s.job.Audit(auditVerification, "plan guard: failed: the base could not be fetched: "+err.Error())
		return "", true, err
	}
	checked := CheckPlanFirst(sessionExec(ctx, s.job, s.sessionID), s.containerDir, base, head, number)
	var refused *PlanNotFirstError
	switch {
	case checked == nil:
		s.job.Audit(auditVerification, "plan guard: passed ("+PlanPath(number)+")")
		return "", false, nil
	case errors.As(checked, &refused):
		s.job.Audit(auditVerification, "plan guard: refused: "+refused.Error())
		s.feedback = planNotFirstFeedback(refused)
		s.job.Memory().AddFeedback(s.feedback)
		state, err := s.nextRoundWithEvidence(ctx, "the epic's plan is not in the branch's first commit", func(budget int) string {
			if summary := "The first commit does not carry " + refused.Path + "."; len(summary) <= budget {
				return summary
			}
			return ""
		})
		return state, true, err
	default:
		s.job.Audit(auditVerification, "plan guard: failed: "+checked.Error())
		return "", true, checked
	}
}

// planNotFirstFeedback is what the worker is told about an epic branch whose
// first commit does not carry the plan.
func planNotFirstFeedback(refused *PlanNotFirstError) string {
	var b strings.Builder
	b.WriteString("The daemon refused your branch before verification and review.\n\nThis branch lands epic #")
	b.WriteString(strconv.Itoa(refused.Epic))
	b.WriteString(", and its first commit must carry the epic's plan, ")
	b.WriteString(refused.Path)
	b.WriteString(". A plan added in a later commit does not count.\n")
	if refused.Commit == "" {
		b.WriteString("The branch has no commit past its base yet: commit the plan first.\n")
	} else {
		b.WriteString("The first commit is ")
		b.WriteString(refused.Commit)
		b.WriteString(", and it neither adds nor changes that file.\n")
	}
	return b.String()
}
