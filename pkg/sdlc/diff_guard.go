package sdlc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// THE DAEMON'S OWN CHECK OF EVERY PUSHED DIFF (owner decision F5 (b)).
//
// The worker image's hooks refuse a commit that touches a protected path or
// carries a credential, but a hook runs in the worker's own container and a
// worker can bypass it (--no-verify, a rewritten hook, a plain push). So under
// a profile that protects anything, the runner's validating phase checks the
// diff that was actually pushed, in the attempt's container, before
// verification and review see it. It is the daemon's gate, not an entry in
// the binding's verification list: a binding cannot configure it away.

// diffGuardBase is what a base branch name may be before it is written into a
// shell line: the guard refuses anything else rather than quote it.
var diffGuardBase = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// diffGuardScanner is the credential scanner the guard runs.
const diffGuardScanner = "gitleaks"

// diffGuardNotFound is the exit status a shell gives a command it cannot
// find: the image does not carry the scanner.
const diffGuardNotFound = 127

// ProtectedPaths is the list of paths a pushed diff may not touch under a
// profile. An entry ending in "/" covers every path under it; any other
// entry is an exact path. The standard profile protects nothing.
//
// Under ai-native: REVIEW.md is the review guide, and a change may not
// rewrite the rules it is reviewed under; the workflow directories are the CI
// gates the change must pass.
func ProtectedPaths(p SDLCProfile) []string {
	if p != ProfileAINative {
		return nil
	}
	return []string{"REVIEW.md", ".github/workflows/", ".gitea/workflows/"}
}

// DiffGuardPathsCommand is the shell line that lists every path the pushed
// commits touch against base. --no-renames reports a rename as a delete and an
// add, so a protected path renamed away is listed under its old name too.
func DiffGuardPathsCommand(base string) string {
	return "git diff --no-renames --name-only " + gitRemote + "/" + base + "...HEAD"
}

// DiffGuardCredentialsCommand is the shell line that scans the pushed commits
// for credentials: the same invocation CI runs.
func DiffGuardCredentialsCommand(base string) string {
	return diffGuardScanner + ` git --no-banner --redact --exit-code 1 --log-opts="--no-merges ` +
		gitRemote + "/" + base + `..HEAD" .`
}

// PushedDiffRefusedError is a pushed diff the guard refused: it touches a
// protected path, carries a credential, or both. It is the worker's to fix.
type PushedDiffRefusedError struct {
	// Paths are the protected paths the diff touches.
	Paths []string
	// Credentials is true when the scanner found a credential.
	Credentials bool
	// Evidence is the scanner's redacted report.
	Evidence string
}

func (e *PushedDiffRefusedError) Error() string {
	var parts []string
	if len(e.Paths) > 0 {
		parts = append(parts, "it touches protected path(s) "+strings.Join(e.Paths, ", "))
	}
	if e.Credentials {
		parts = append(parts, "it carries a credential")
	}
	return "the pushed diff was refused: " + strings.Join(parts, "; ")
}

// DiffGuardUnavailableError is a guard that could not run because the image
// lacks a tool it needs. It is the operator's to repair, and it fails closed.
type DiffGuardUnavailableError struct {
	Tool   string
	Detail string
}

func (e *DiffGuardUnavailableError) Error() string {
	msg := "the pushed-diff guard cannot run: " + e.Tool + " is not on the worker image"
	if e.Detail != "" {
		msg += " (" + e.Detail + ")"
	}
	return msg
}

// CheckPushedDiff holds the diff pushed in workDir against base to the
// profile's protected paths and scans it for credentials. A profile with no
// protected list runs nothing and passes.
func CheckPushedDiff(exec sessionExecFunc, workDir, base string, profile SDLCProfile) error {
	protected := ProtectedPaths(profile)
	if len(protected) == 0 {
		return nil
	}
	if !diffGuardBase.MatchString(base) || strings.Contains(base, "..") || strings.HasPrefix(base, "-") {
		return &InvalidInputError{Field: "base", Message: "the base branch name is not one the diff guard runs against"}
	}
	run := func(line string) (*orchestration.ExecResult, error) {
		result, err := exec(&orchestration.ExecSpec{Cmd: []string{verificationShell, "-c", line}, WorkDir: workDir})
		if err != nil {
			return nil, err
		}
		if result == nil {
			return nil, fmt.Errorf("the diff guard's %q returned no result", line)
		}
		return result, nil
	}

	listed, err := run(DiffGuardPathsCommand(base))
	if err != nil {
		return fmt.Errorf("the diff guard could not list the pushed paths: %w", err)
	}
	if listed.ExitCode != 0 {
		return fmt.Errorf("the diff guard could not list the pushed paths: git exited %d: %s",
			listed.ExitCode, diagnosticTail(listed.Stderr))
	}
	// A PATH HIT ENDS THE CHECK: the diff is refused either way, and the round
	// that restores the path is scanned again in full before review.
	if hits := protectedTouched(listed.Stdout, protected); len(hits) > 0 {
		return &PushedDiffRefusedError{Paths: hits}
	}
	refused := &PushedDiffRefusedError{}

	scanned, err := run(DiffGuardCredentialsCommand(base))
	if err != nil {
		return fmt.Errorf("the diff guard could not scan for credentials: %w", err)
	}
	switch scanned.ExitCode {
	case 0:
	case 1:
		refused.Credentials = true
		refused.Evidence = diagnosticTail(scanned.Stdout + "\n" + scanned.Stderr)
	case diffGuardNotFound:
		return &DiffGuardUnavailableError{Tool: diffGuardScanner, Detail: diagnosticTail(scanned.Stderr)}
	default:
		return fmt.Errorf("the diff guard's credential scan failed: %s exited %d: %s",
			diffGuardScanner, scanned.ExitCode, diagnosticTail(scanned.Stderr))
	}
	if !refused.Credentials {
		return nil
	}
	return refused
}

// protectedTouched is every listed path the protected list covers, in the
// order git listed them.
func protectedTouched(listing string, protected []string) []string {
	var hits []string
	for _, line := range strings.Split(listing, "\n") {
		path := strings.TrimSpace(line)
		if path == "" {
			continue
		}
		for _, entry := range protected {
			if path == entry || (strings.HasSuffix(entry, "/") && strings.HasPrefix(path, entry)) {
				hits = append(hits, path)
				break
			}
		}
	}
	return hits
}

// DiffGuardNoCheckoutError is a run under a guarded profile that reached
// validation with no session or checkout to check the pushed diff in. It
// fails closed: an unchecked diff never reaches review.
type DiffGuardNoCheckoutError struct {
	TaskID string
}

func (e *DiffGuardNoCheckoutError) Error() string {
	return "task " + e.TaskID + ": the pushed-diff guard has no session or checkout to run in"
}

// guardPushedDiff runs CheckPushedDiff for the validating phase. done reports
// whether the guard decided the state (a round, a park); when it is false the
// diff passed, or the binding names no guarded profile, and validation goes on.
func (s *runnerRun) guardPushedDiff(ctx context.Context) (state orchestration.JobState, done bool, err error) {
	profile := s.attempt.binding.Profile
	if len(ProtectedPaths(profile)) == 0 {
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
	checked := CheckPushedDiff(sessionExec(ctx, s.job, s.sessionID), s.containerDir, s.delivery.Base, profile)
	var refused *PushedDiffRefusedError
	var unavailable *DiffGuardUnavailableError
	switch {
	case checked == nil:
		s.job.Audit(auditVerification, "diff guard: passed (profile "+string(profile)+")")
		return "", false, nil
	case errors.As(checked, &refused):
		s.job.Audit(auditVerification, "diff guard: refused: "+refused.Error()+evidenceSuffix(refused.Evidence))
		s.feedback = diffRefusedFeedback(refused)
		s.job.Memory().AddFeedback(s.feedback)
		state, err := s.nextRoundWithEvidence(ctx, "the pushed diff was refused", func(budget int) string {
			if summary := publicDiffRefusal(refused); len(summary) <= budget {
				return summary
			}
			return ""
		})
		return state, true, err
	case errors.As(checked, &unavailable):
		s.job.Audit(auditVerification, "diff guard: unavailable: "+unavailable.Error())
		reason, composeErr := ComposeBlockedReason(UnblockCondition{Kind: UnblockOperatorRepair},
			"The pushed diff cannot be checked on this node: "+unavailable.Error()+". Rebuild the worker image "+
				"with make build-worker-image so it carries "+unavailable.Tool+", then readmit the task. "+
				"No worker turn was charged for it.")
		if composeErr != nil {
			return "", true, composeErr
		}
		return s.park(orchestration.TaskBlockKindBlocked, reason, orchestration.FaultConfigError), true, nil
	default:
		s.job.Audit(auditVerification, "diff guard: failed: "+checked.Error())
		return "", true, checked
	}
}

// evidenceSuffix renders the scanner's redacted report after an audit line.
func evidenceSuffix(evidence string) string {
	if evidence == "" {
		return ""
	}
	return "\n" + evidence
}

// diffRefusedFeedback is what the worker is told about a refused diff: which
// protected paths to put back, and that a credential must leave the history.
func diffRefusedFeedback(refused *PushedDiffRefusedError) string {
	var b strings.Builder
	b.WriteString("The daemon refused the diff you pushed before verification and review.\n")
	if len(refused.Paths) > 0 {
		b.WriteString("\nIt touches protected path(s) this project's profile does not let a change rewrite: ")
		b.WriteString(strings.Join(refused.Paths, ", "))
		b.WriteString(".\nRestore them to the base branch's content in a new commit.\n")
	}
	if refused.Credentials {
		b.WriteString("\nThe credential scanner (gitleaks) found a credential in the pushed commits. ")
		b.WriteString("Remove it from the change and load it from configuration instead; ")
		b.WriteString("treat the credential as exposed.\n")
		if refused.Evidence != "" {
			b.WriteString("\nThe scanner's report (redacted):\n")
			b.WriteString(refused.Evidence)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// publicDiffRefusal is the refusal as an escalation may publish it: the
// protected paths by name, a credential only as "a credential".
func publicDiffRefusal(refused *PushedDiffRefusedError) string {
	var parts []string
	if len(refused.Paths) > 0 {
		parts = append(parts, "protected path(s): "+strings.Join(refused.Paths, ", "))
	}
	if refused.Credentials {
		parts = append(parts, "a credential")
	}
	return "The pushed diff touches " + strings.Join(parts, " and ") + "."
}
