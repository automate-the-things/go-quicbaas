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
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// The train's git, as argument vectors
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

// =============================================================================
// The signed no-fast-forward branch merge
// =============================================================================
//
// The same scripts and expectations as the train builder's cases: the merge
// is the train's, moved, so what it proved there it proves here.

// newScriptedMerger is a merger on the scripted container, with the steps it
// records its evidence in.
func newScriptedMerger(git *scriptedGit) (*branchMerger, *gitSteps) {
	project := testOrchProject()
	steps := &gitSteps{exec: git.exec, taskID: "merge_train:proj-1"}
	return &branchMerger{
		steps: steps,
		publisher: &publisher{exec: git.exec, project: project, taskID: "merge_train:proj-1",
			admit: func() error { return nil }},
		project: project,
		workDir: "/workspace/api",
	}, steps
}

// signingScriptedMerger is a scripted merger whose project signs with the
// test key and trusts retiredSigningKey until testRetiredAt.
func signingScriptedMerger(git *scriptedGit) *branchMerger {
	merger, _ := newScriptedMerger(git)
	merger.signing = &SigningSession{PublicKey: testSigningKey}
	merger.publisher.signing = merger.signing
	merger.project.Git.Signing.Retired = []orchestration.RetiredSigningKey{
		{PublicKey: retiredSigningKey, RetiredAt: testRetiredAt},
	}
	return merger
}

var mergeHead = branchMergeHead{Branch: "issue/1-widget", HeadSHA: "abc123", Message: "Merge #101: Fix the widget"}

func TestBranchMerge_AChangeIsMergedAtItsApprovedHead(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		"rev-parse HEAD":       {Stdout: "merged1\n"},
	}}
	merger, _ := newScriptedMerger(git)
	commit, refusal, err := merger.merge(mergeHead)
	if err != nil || refusal != nil {
		t.Fatalf("merge = %q %+v %v", commit, refusal, err)
	}
	if commit != "merged1" {
		t.Fatalf("commit = %q, want the branch's new head", commit)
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
			t.Fatalf("the merge ran %q", forbidden)
		}
	}
}

func TestBranchMerge_ABranchThatMovedIsEjectedNotMerged(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "def456\n"},
	}}
	merger, _ := newScriptedMerger(git)
	_, refusal, err := merger.merge(mergeHead)
	if err != nil {
		t.Fatal(err)
	}
	if refusal == nil || refusal.Reason != mergeRefusedHeadMoved {
		t.Fatalf("refusal = %+v, want head moved", refusal)
	}
	if git.ranLine("merge") {
		t.Fatal("a head nobody approved was merged onto the branch")
	}
}

func TestBranchMerge_AConflictIsAbortedAndNamed(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		"merge --no-ff --no-edit -m Merge #101: Fix the widget abc123": {ExitCode: 1, Stdout: "CONFLICT (content)"},
		"diff --name-only --diff-filter=U":                             {Stdout: "pkg/widget.go\ndocs/widget.md\n"},
	}}
	merger, _ := newScriptedMerger(git)
	_, refusal, err := merger.merge(mergeHead)
	if err != nil {
		t.Fatal(err)
	}
	if refusal == nil || refusal.Reason != mergeRefusedConflict ||
		!strings.Contains(refusal.Detail, "pkg/widget.go") || !strings.Contains(refusal.Detail, "docs/widget.md") {
		t.Fatalf("refusal = %+v, want a conflict naming both files", refusal)
	}
	if !git.ranLine("merge --abort") {
		t.Fatal("the conflicted merge was left on the branch")
	}
}

// TestBranchMerge_AMergeThatFailsForAnotherReasonIsAnError proves a failure
// that is not a conflict is not blamed on the change: with nothing to abort,
// the abort fails and the merge reports it.
func TestBranchMerge_AMergeThatFailsForAnotherReasonIsAnError(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		"merge --no-ff --no-edit -m Merge #101: Fix the widget abc123": {ExitCode: 128, Stderr: "error: gpg failed to sign the data"},
		"merge --abort": {ExitCode: 128, Stderr: "fatal: There is no merge to abort"},
	}}
	merger, _ := newScriptedMerger(git)
	_, refusal, err := merger.merge(mergeHead)
	if refusal != nil || err == nil {
		t.Fatalf("merge = %+v %v, want an error and no refusal", refusal, err)
	}
}

func TestBranchMerge_AFailedFetchIsAnError(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"fetch origin refs/heads/issue/1-widget": {ExitCode: 128, Stderr: "fatal: unable to access"},
	}}
	merger, _ := newScriptedMerger(git)
	if _, refusal, err := merger.merge(mergeHead); err == nil || refusal != nil {
		t.Fatalf("merge = %+v %v, want the fetch the forge refused reported", refusal, err)
	}
}

func TestBranchMerge_ACarWithAnUntrustedCommitIsEjectedBeforeItIsMerged(t *testing.T) {
	stranger := outgoingCommit{SHA: "0badc0ffee", Status: "U", Signer: "SHA256:stranger"}
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		carLogCommand:          {Stdout: stranger.logLine() + "\n"},
	}}
	_, refusal, err := signingScriptedMerger(git).merge(mergeHead)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if refusal == nil || refusal.Reason != mergeRefusedUnsigned {
		t.Fatalf("refusal = %+v, want unsigned", refusal)
	}
	for _, want := range []string{"0badc0f", `"U"`, "SHA256:stranger"} {
		if !strings.Contains(refusal.Detail, want) {
			t.Fatalf("detail %q does not name %q", refusal.Detail, want)
		}
	}
	if git.ranLine("merge") {
		t.Fatal("a head with an untrusted commit was merged onto the branch")
	}
}

func TestBranchMerge_ACarSignedByTheRetiredKeyBeforeItsRetirementRides(t *testing.T) {
	pre := outgoingCommit{SHA: "df8ae49c", Status: "G", Signer: retiredSigningFingerprint, Time: testRetiredAt.Add(-72 * time.Hour)}
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		"rev-parse HEAD":       {Stdout: "merged1\n"},
		carLogCommand:          {Stdout: pre.logLine() + "\n"},
	}}
	commit, refusal, err := signingScriptedMerger(git).merge(mergeHead)
	if err != nil || refusal != nil || commit != "merged1" {
		t.Fatalf("merge = %q %+v %v, want the head merged", commit, refusal, err)
	}
}

func TestBranchMerge_ACarWhoseCommitsGitCannotListIsAnError(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		carLogCommand:          {ExitCode: 128, Stderr: "fatal: bad revision"},
	}}
	_, refusal, err := signingScriptedMerger(git).merge(mergeHead)
	var cmdErr *PublishCommandError
	if !errors.As(err, &cmdErr) || refusal != nil {
		t.Fatalf("merge = %+v %v, want the listing failure reported, not a refusal", refusal, err)
	}
}

func TestBranchMerge_ACarWithAnAttributionTrailerIsEjectedBeforeItIsMerged(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		carTrailerLogCommand:   {Stdout: "abc123\x1fFix the widget\n\nCo-Authored-By: Claude <noreply@anthropic.com>\n\x1e"},
	}}
	merger, _ := newScriptedMerger(git)
	_, refusal, err := merger.merge(mergeHead)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if refusal == nil || refusal.Reason != mergeRefusedAttribution {
		t.Fatalf("refusal = %+v, want attribution", refusal)
	}
	for _, want := range []string{"abc123", "an AI attribution trailer"} {
		if !strings.Contains(refusal.Detail, want) {
			t.Errorf("detail %q does not name %q", refusal.Detail, want)
		}
	}
	// The trailer line is never published: it can carry a name or an address.
	if strings.Contains(refusal.Detail, "Co-Authored-By") {
		t.Errorf("detail %q quotes the trailer line", refusal.Detail)
	}
	if git.ranLine("merge") {
		t.Fatal("a head with an attribution trailer was merged onto the branch")
	}
}

func TestBranchMerge_ACleanCarRidesPastTheTrailerCheck(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		carTrailerLogCommand:   {Stdout: "abc123\x1fFix the widget\n\nRefs #12\n\x1e"},
		"rev-parse HEAD":       {Stdout: "merged1\n"},
	}}
	merger, _ := newScriptedMerger(git)
	head, refusal, err := merger.merge(mergeHead)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if refusal != nil || head != "merged1" {
		t.Fatalf("merge = %q, %+v; want merged1 and no refusal", head, refusal)
	}
	if !git.ranLine("log " + verifyTrailersFormat) {
		t.Fatal("the head's commit messages were not checked for an attribution trailer")
	}
}

// TestBranchMerge_EvidenceIsTheCallersSteps proves the merger records into
// the steps its caller holds, not a copy: the caller's evidence shows the
// fetch and the merge.
func TestBranchMerge_EvidenceIsTheCallersSteps(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD": {Stdout: "abc123\n"},
		"rev-parse HEAD":       {Stdout: "merged1\n"},
	}}
	merger, steps := newScriptedMerger(git)
	if _, refusal, err := merger.merge(mergeHead); err != nil || refusal != nil {
		t.Fatalf("merge: %+v %v", refusal, err)
	}
	var fetched, merged bool
	for _, step := range steps.steps {
		fetched = fetched || strings.Contains(step.Command, "fetch origin refs/heads/issue/1-widget")
		merged = merged || strings.Contains(step.Command, "merge --no-ff")
	}
	if !fetched || !merged {
		t.Fatalf("the caller's steps = %+v, want the fetch and the merge", steps.steps)
	}
}
