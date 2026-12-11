package sdlc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	softwarefactoryworker "github.com/jeremyhahn/go-quicbaas/deployments/agents/software-factory-worker"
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
//
// THE RANGE IS PINNED BY THE DAEMON. The guard diffs and scans the commit the
// daemon published (refs/heads/<branch>, recorded as the delivery's head)
// against the base commit the daemon's own fetch landed on (FETCH_HEAD). It
// never names HEAD or origin/<base>: both live in the worker's checkout, and a
// worker that moved either (a detached HEAD at the base, an update-ref of the
// remote-tracking branch) would leave an empty range that passes anything.
//
// THE SCANNER'S CONFIG, IGNORE FILE AND SOURCE ARE THE IMAGE'S, never the
// checkout's. gitleaks reads a .gitleaks.toml and a .gitleaksignore from its
// source directory, and the worker writes the checkout, so the guard passes
// the image's own config and ignore file (GitleaksGuardDir) and scans with
// that directory as the source, pointing gitleaks' git log at the checkout's
// repository through GIT_DIR. A committed or working-tree allowlist cannot
// hide a credential from it.

// diffGuardBase is what a base branch name may be before the daemon fetches
// it: the guard refuses anything else rather than quote it.
var diffGuardBase = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// diffGuardCommit is what a commit ID may be before it is written into a
// shell line: the guard refuses anything else rather than quote it. It admits
// no ref syntax ("/", ".", "~", "^"), so it cannot name a branch the worker
// can move.
var diffGuardCommit = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,127}$`)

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
// gates the change must pass; .gitleaks.toml and .gitleaksignore at the root
// are the config and allowlist CI's credential scan reads.
func ProtectedPaths(p SDLCProfile) []string {
	if p != ProfileAINative {
		return nil
	}
	return []string{"REVIEW.md", ".github/workflows/", ".gitea/workflows/", ".gitleaks.toml", ".gitleaksignore"}
}

// DiffGuardPathsCommand is the shell line that lists every path the pushed
// commits touch: the commit the daemon published (headCommit) against the base
// commit the daemon's own fetch landed on (baseCommit), never HEAD or
// origin/<base>, which the worker can move. --no-renames reports a rename as a
// delete and an add, so a protected path renamed away is listed under its old
// name too.
func DiffGuardPathsCommand(baseCommit, headCommit string) string {
	return diffGuardGitEnv + "git --no-replace-objects diff --no-renames --name-only " + baseCommit + "..." + headCommit
}

// diffGuardGitEnv starts both guard lines: git, and the git log gitleaks runs,
// ignore refs/replace/* and info/grafts, which the worker can write in its
// checkout to show the guard a tree other than the one pushed. The graft file
// is a path that can never exist, so git reads no grafts. The system and
// global config are not read, and core.attributesFile is set through the
// environment (gitleaks runs git itself, so a -c flag would not reach it):
// what the guard's git reads beyond the objects is only the checkout's own
// .git/config and .git/info/attributes, which diffGuardLogOpts neutralises.
const diffGuardGitEnv = "GIT_NO_REPLACE_OBJECTS=1 GIT_GRAFT_FILE=/dev/null/no-grafts " +
	"GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null " +
	"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.attributesFile GIT_CONFIG_VALUE_0=/dev/null "

// diffGuardLogOpts is the git log gitleaks scans the pushed commits through.
// .git/info/attributes and .git/config are the worker's: "* -diff" there makes
// git log print "Binary files differ", and a diff.<driver>.textconv or
// diff.external prints whatever the worker's command says, either hiding a
// credential. --text, --no-textconv and --no-ext-diff make git log print the
// pushed bytes whatever those files say.
func diffGuardLogOpts(baseCommit, headCommit string) string {
	return "--no-merges --text --no-textconv --no-ext-diff " + baseCommit + ".." + headCommit
}

// DiffGuardCredentialsCommand is the shell line that scans the pushed commits
// for credentials: the scanner and rules CI runs, with the image's own config
// and empty ignore file, over the commits between the daemon's fetched base
// commit and the commit the daemon published, never HEAD or origin/<base>,
// which the worker can move. The source is the image's GitleaksGuardDir, not
// the checkout, so no file the worker writes is read as config or allowlist;
// GIT_DIR points gitleaks' git log at the checkout's repository. An image
// without that directory exits diffGuardNotFound: an operator fault.
func DiffGuardCredentialsCommand(baseCommit, headCommit string) string {
	dir := softwarefactoryworker.GitleaksGuardDir
	return `[ -r ` + dir + `/gitleaks.toml ] && [ -r ` + dir + `/.gitleaksignore ] || { echo "` + dir +
		` is not on the worker image" >&2; exit 127; }; ` +
		`GIT_DIR="$PWD/.git" ` + diffGuardGitEnv +
		diffGuardScanner + ` git --no-banner --redact --exit-code 1 --config ` + dir + `/gitleaks.toml` +
		` --gitleaks-ignore-path ` + dir + `/.gitleaksignore --log-opts="` +
		diffGuardLogOpts(baseCommit, headCommit) + `" ` + dir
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

// CheckPushedDiff holds the commits between baseCommit and headCommit, in
// workDir, to the profile's protected paths and scans them for credentials.
// Both are commit IDs the daemon resolved itself (its fetch of the base, the
// commit it published); a ref name is refused. A profile with no protected
// list runs nothing and passes.
func CheckPushedDiff(exec sessionExecFunc, workDir, baseCommit, headCommit string, profile SDLCProfile) error {
	protected := ProtectedPaths(profile)
	if len(protected) == 0 {
		return nil
	}
	if !diffGuardCommit.MatchString(baseCommit) {
		return &InvalidInputError{Field: "base", Message: "the base commit is not one the diff guard runs against"}
	}
	if !diffGuardCommit.MatchString(headCommit) || headCommit == "HEAD" {
		return &InvalidInputError{Field: "head", Message: "the pushed head commit is not one the diff guard runs against"}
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

	listed, err := run(DiffGuardPathsCommand(baseCommit, headCommit))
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

	scanned, err := run(DiffGuardCredentialsCommand(baseCommit, headCommit))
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
	branch := s.delivery.Base
	if !diffGuardBase.MatchString(branch) || strings.Contains(branch, "..") || strings.HasPrefix(branch, "-") {
		err := &InvalidInputError{Field: "base", Message: "the base branch name is not one the diff guard runs against"}
		s.job.Audit(auditVerification, "diff guard: failed: "+err.Error())
		return "", true, err
	}
	// The head is the commit the daemon published, never the worker's HEAD.
	head := s.delivery.HeadSHA
	if head == "" {
		published, err := s.publisher(ctx).Head(s.publishPlan())
		if err != nil {
			s.job.Audit(auditVerification, "diff guard: failed: the published head could not be read: "+err.Error())
			return "", true, err
		}
		head = published
	}
	// The base is the commit the daemon's own fetch landed on, never the
	// worker's origin/<base>.
	base, err := s.publisher(ctx).FetchBase(s.publishPlan())
	if err != nil {
		s.job.Audit(auditVerification, "diff guard: failed: the base could not be fetched: "+err.Error())
		return "", true, err
	}
	checked := CheckPushedDiff(sessionExec(ctx, s.job, s.sessionID), s.containerDir, base, head, profile)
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
