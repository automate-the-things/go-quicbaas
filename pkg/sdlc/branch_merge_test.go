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
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// The merge's git, as argument vectors
// =============================================================================
//
// The builder is driven against a scripted container: every command it runs is
// recorded, and each answers what git would. What is proven is the SHAPE of the
// build — a merge per change, never a rebase or a force, a conflict aborted
// rather than resolved, and a push through the one publication path.

// scriptedGit answers git commands by their subcommand line, configuration
// stripped. A command with no script succeeds with no output.
type scriptedGit struct {
	answers map[string]*orchestration.ExecResult
	ran     [][]string

	// specs are the commands exactly as they were run, configuration and
	// environment included.
	specs []*orchestration.ExecSpec
}

func (g *scriptedGit) exec(spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	_, args := splitGitConfig(spec.Cmd[1:])
	g.ran = append(g.ran, args)
	g.specs = append(g.specs, spec)
	if answer, ok := g.answers[strings.Join(args, " ")]; ok {
		return answer, nil
	}
	// THE COUNT MATCHES THE LOG, AS IT DOES IN GIT. The trailer check counts
	// a range before it reads that range's log, so an unscripted
	// "rev-list --count <range>" answers the number of complete records in
	// the scripted trailer log for the same range (0 when that log is not
	// scripted). A test that models a log cut short scripts the count itself.
	if len(args) == 3 && args[0] == "rev-list" && args[1] == "--count" {
		return &orchestration.ExecResult{Stdout: itoa(g.loggedCommits(args[2])) + "\n"}, nil
	}
	return &orchestration.ExecResult{}, nil
}

// loggedCommits is how many complete records the scripted trailer log for
// rangeSpec holds: the pieces of its record split that carry a field
// separator, which is what verifyTrailersRange counts.
func (g *scriptedGit) loggedCommits(rangeSpec string) int {
	answer, ok := g.answers["log "+verifyTrailersFormat+" "+rangeSpec]
	if !ok {
		return 0
	}
	n := 0
	for _, record := range strings.Split(answer.Output(), "\x1e") {
		if strings.Contains(record, "\x1f") {
			n++
		}
	}
	return n
}

// ranLine reports whether a command whose line starts with prefix ran.
func (g *scriptedGit) ranLine(prefix string) bool {
	for _, args := range g.ran {
		if strings.HasPrefix(strings.Join(args, " "), prefix) {
			return true
		}
	}
	return false
}

func newScriptedBuilder(git *scriptedGit) *branchMerger {
	project := testOrchProject()
	return &branchMerger{
		gitSteps: gitSteps{exec: git.exec, taskID: "epic_fold:proj-1"},
		publisher: &publisher{exec: git.exec, project: project, taskID: "epic_fold:proj-1",
			admit: func() error { return nil }},
		project: project,
		workDir: "/workspace/api",
		target:  "issue/2362-epic",
	}
}

var buildSource = mergeSource{PullRequest: 101, Title: "Fix the widget", Branch: "issue/1-widget", HeadSHA: "abc123"}

func TestBranchMerge_AChangeIsMergedAtItsApprovedHead(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		"rev-parse HEAD":       {Stdout: "merged1\n"},
	}}
	builder := newScriptedBuilder(git)
	commit, refusal, err := builder.Merge(buildSource)
	if err != nil || refusal != nil {
		t.Fatalf("Add = %q %+v %v", commit, refusal, err)
	}
	if commit != "merged1" {
		t.Fatalf("commit = %q, want the target's new head", commit)
	}
	if !git.ranLine("fetch origin refs/heads/issue/1-widget") {
		t.Fatalf("the change's branch was not fetched: %v", git.ran)
	}
	var merge []string
	for _, args := range git.ran {
		if len(args) > 0 && args[0] == "merge" {
			merge = args
		}
	}
	if !slices.Contains(merge, "--no-ff") || merge[len(merge)-1] != "abc123" ||
		!slices.Contains(merge, "Merge #101: Fix the widget") {
		t.Fatalf("merge = %v, want a no-fast-forward merge of the approved head", merge)
	}
	for _, forbidden := range []string{"rebase", "reset", "push --force", "commit --amend"} {
		if git.ranLine(forbidden) {
			t.Fatalf("the build ran %q", forbidden)
		}
	}
}

func TestBranchMerge_ABranchThatMovedIsEjectedNotMerged(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "def456\n"},
	}}
	_, refusal, err := newScriptedBuilder(git).Merge(buildSource)
	if err != nil {
		t.Fatal(err)
	}
	if refusal == nil || refusal.Reason != mergeRefusedHeadMoved {
		t.Fatalf("refusal = %+v, want head moved", refusal)
	}
	if git.ranLine("merge") {
		t.Fatal("a head nobody approved was merged onto the target")
	}
}

func TestBranchMerge_AConflictIsAbortedAndNamed(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		"merge --no-ff --no-edit -m Merge #101: Fix the widget abc123": {ExitCode: 1, Stdout: "CONFLICT (content)"},
		"diff --name-only --diff-filter=U":                             {Stdout: "pkg/widget.go\ndocs/widget.md\n"},
	}}
	_, refusal, err := newScriptedBuilder(git).Merge(buildSource)
	if err != nil {
		t.Fatal(err)
	}
	if refusal == nil || refusal.Reason != mergeRefusedConflict ||
		!strings.Contains(refusal.Detail, "pkg/widget.go") || !strings.Contains(refusal.Detail, "docs/widget.md") {
		t.Fatalf("refusal = %+v, want a conflict naming both files", refusal)
	}
	if !git.ranLine("merge --abort") {
		t.Fatal("the conflicted merge was left in the target")
	}
}

// TestBranchMerge_AMergeThatFailsForAnotherReasonIsAnError proves a failure
// that is not a conflict is not blamed on the change: with nothing to abort,
// the abort fails and the build reports it.
func TestBranchMerge_AMergeThatFailsForAnotherReasonIsAnError(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		"merge --no-ff --no-edit -m Merge #101: Fix the widget abc123": {ExitCode: 128, Stderr: "error: gpg failed to sign the data"},
		"merge --abort": {ExitCode: 128, Stderr: "fatal: There is no merge to abort"},
	}}
	_, refusal, err := newScriptedBuilder(git).Merge(buildSource)
	if refusal != nil || err == nil {
		t.Fatalf("Add = %+v %v, want an error and no refusal", refusal, err)
	}
}

func TestBranchMerge_AFailedFetchIsAnError(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"fetch origin refs/heads/issue/1-widget": {ExitCode: 128, Stderr: "fatal: unable to access"},
	}}
	if _, _, err := newScriptedBuilder(git).Merge(buildSource); err == nil {
		t.Fatal("a fetch the forge refused was not reported")
	}
}

// TestBranchMerge_PushIsAPlainPushOfTheTarget proves SF-TR-07: the merged
// branch is published by a plain push of the branch merged into, never a
// force-push, and no train/ or queue/ branch is made.
func TestBranchMerge_PushIsAPlainPushOfTheTarget(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse refs/heads/issue/2362-epic": {Stdout: "merged2\n"},
	}}
	builder := newScriptedBuilder(git)
	head, err := builder.Push()
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if head != "merged2" {
		t.Fatalf("head = %q", head)
	}
	if !git.ranLine("push origin issue/2362-epic") {
		t.Fatalf("pushes = %v, want a plain push of issue/2362-epic", git.ran)
	}
	if git.ranLine("push --force") || git.ranLine("push -f") || git.ranLine("rebase") {
		t.Fatal("the merge force-pushed or rebased")
	}
	for _, args := range git.ran {
		if line := strings.Join(args, " "); strings.Contains(line, "train/") || strings.Contains(line, "queue/") {
			t.Fatalf("command %q names a train branch", line)
		}
	}
}

func TestBranchMerge_PushRefusedByAdmissionPushesNothing(t *testing.T) {
	git := &scriptedGit{}
	builder := newScriptedBuilder(git)
	builder.publisher.admit = func() error { return errors.New("the attempt no longer holds the branch") }
	if _, err := builder.Push(); err == nil {
		t.Fatal("a push admission refused was made")
	}
	if git.ranLine("push") {
		t.Fatal("a refused push reached git push")
	}
}

func TestBranchMerge_BaseIsTheCheckoutsHead(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{"rev-parse HEAD": {Stdout: "base9\n"}}}
	base, err := newScriptedBuilder(git).Base()
	if err != nil || base != "base9" {
		t.Fatalf("Base = %q %v", base, err)
	}
}
