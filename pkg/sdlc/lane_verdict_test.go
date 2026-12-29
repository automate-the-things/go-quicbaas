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
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// fakeLaneGateVerifier records the criteria each Verify call got and answers
// with the canned results.
type fakeLaneGateVerifier struct {
	results []orchestration.ValidationResult
	passed  bool
	err     error
	calls   [][]orchestration.ReviewCriterion
	// onVerify, when set, answers instead of the canned fields: it is how a
	// test makes the outcome depend on the tree checked out at the time.
	onVerify func() ([]orchestration.ValidationResult, bool, error)
}

func (f *fakeLaneGateVerifier) Verify(_ context.Context, criteria []orchestration.ReviewCriterion) ([]orchestration.ValidationResult, bool, error) {
	f.calls = append(f.calls, criteria)
	if f.onVerify != nil {
		return f.onVerify()
	}
	return f.results, f.passed, f.err
}

// TestSF_VG_04_LaneVerifyGates covers SF-VG-04 and SF-D-20 (plan #2361 seam
// 2): the lane's gates run in order on the committed tip, the first refusing
// gate ends the run, each gate that ran keeps its log, and an infrastructure
// failure is an error rather than a verdict.
func TestSF_VG_04_LaneVerifyGates(t *testing.T) {
	const (
		base    = "origin/main"
		mainSHA = "5555555555555555555555555555555555555555"
		tip     = "1111111111111111111111111111111111111111"
		c2      = "2222222222222222222222222222222222222222"
		tree    = "3333333333333333333333333333333333333333"
		signers = "/work/.lane/allowed_signers"
		keygen  = "/usr/bin/ssh-keygen"
		agent   = "agent@example.test"
		secret  = "eyJ" + "hbGciOiJIUzI1NiJ9" + "." + "eyJ" + "zdWIiOiJsYW5lIn0" + "." + "c2lnbmF0dXJlLXZhbHVl" // split so a secret scanner does not flag the fixture
	)
	trusted, trustedFP := provenanceTestKey(t)
	rangeSpec := base + ".." + tip

	pinned := func(args ...string) []string {
		return append([]string{"/usr/bin/env", "-u", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_COUNT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE=/dev/null", "LC_ALL=C",
			"/usr/bin/git", "--no-replace-objects", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.filemode=true"}, args...)
	}
	argvConfig := pinned("config", "--local", "--name-only", "--list")
	argvShallow := pinned("rev-parse", "--is-shallow-repository")
	argvHead := pinned("rev-parse", "HEAD")
	argvStatus := pinned("status", "--porcelain=v1", "--untracked-files=all", "--ignored")
	const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	argvEmptyTree := pinned("hash-object", "-t", "tree", "/dev/null")
	argvTreeStat := pinned("diff-tree", "-r", "--no-renames", "--shortstat", emptyTree, tip)
	// The index is read through a fixed script that answers in two lines
	// at most, however large the listing is.
	const indexScript = `n=$("$@" | /usr/bin/wc -l); { "$@"; printf 'X %d %d\n' "$?" "$n"; } | /usr/bin/grep -v '^H ' | /usr/bin/head -n 2`
	argvIndex := append([]string{"/usr/bin/env", "LC_ALL=C", "/bin/sh", "-c", indexScript, "lane-index"}, pinned("ls-files", "-v")...)
	argvCount := pinned("rev-list", "--count", rangeSpec)
	argvSig := pinned("-c", "gpg.format=ssh", "-c", "gpg.ssh.program="+keygen,
		"-c", "gpg.ssh.allowedSignersFile="+signers, "log", "--format=%H%x1f%G?%x1f%ae%x1f%GF", rangeSpec)
	argvBody := pinned("log", "-z", "--format=%H%x1f%B", rangeSpec)
	argvMerge := pinned("merge-tree", "--write-tree", "--name-only", "--no-messages", mainSHA, tip)
	argvReadMerge := pinned("read-tree", "-u", "--reset", tree)
	argvClean := pinned("clean", "-ffdx", "-q")
	argvReadTip := pinned("read-tree", "-u", "--reset", tip)
	key := func(argv []string) string { return strings.Join(argv, " ") }
	sigLine := func(sha string) string {
		return sha + "\x1fG\x1f" + agent + "\x1f" + trustedFP
	}
	cleanResults := func() map[string]*container.ExecResult {
		return map[string]*container.ExecResult{
			key(argvConfig):    {Stdout: "core.repositoryformatversion\ncore.filemode\ncore.bare\ncore.logallrefupdates\nremote.origin.url\nremote.origin.fetch\nbranch.main.remote\nbranch.main.merge\n"},
			key(argvShallow):   {Stdout: "false\n"},
			key(argvHead):      {Stdout: tip + "\n"},
			key(argvStatus):    {Stdout: ""},
			key(argvEmptyTree): {Stdout: emptyTree + "\n"},
			key(argvTreeStat):  {Stdout: " 1 file changed, 3 insertions(+)\n"},
			key(argvIndex):     {Stdout: "X 0 1\n"},
			key(argvCount):     {Stdout: "2\n"},
			key(argvSig):       {Stdout: sigLine(tip) + "\n" + sigLine(c2) + "\n"},
			key(argvBody): {Stdout: tip + "\x1ffeat: one\n\nRefs #1\n\x00" +
				c2 + "\x1ffeat: two\n\nRefs #1\n\x00"},
			key(argvMerge): {Stdout: tree + "\n"},
		}
	}
	commands := []string{"make test", " ", "make lint"}
	input := func() LaneVerifyInput {
		return LaneVerifyInput{
			TipSHA:             tip,
			LaneBaseRef:        base,
			MainSHA:            mainSHA,
			AllowedSignersPath: signers,
			SSHKeygenPath:      keygen,
			AgentEmail:         agent,
			TrustedSignerKeys:  []string{trusted},
			Commands:           commands,
		}
	}
	passing := func() *fakeLaneGateVerifier {
		return &fakeLaneGateVerifier{passed: true, results: []orchestration.ValidationResult{
			{Name: "make test", Passed: true, Message: "ok all tests"},
			{Name: "make lint", Passed: true, Message: "lint clean"},
		}}
	}
	ctx := context.Background()

	t.Run("all gates pass in order", func(t *testing.T) {
		r := &fakeProvenanceRunner{results: cleanResults()}
		v := passing()
		got, err := RunLaneVerifyGates(ctx, r, v, input())
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if !got.Passed || got.Gate != "" || got.Check != "" || got.MainSHA != mainSHA {
			t.Fatalf("verdict = %+v, want pass on main %s", got, mainSHA)
		}
		wantGates := []LaneGateLog{
			{Gate: LaneGateProvenance, Name: "provenance", Passed: true, Log: "passed"},
			{Gate: LaneGateMergeTree, Name: "merge_tree", Passed: true, Log: "clean, tree " + tree},
			{Gate: LaneGateProjectVerify, Name: "make test", Passed: true, Log: "ok all tests"},
			{Gate: LaneGateProjectVerify, Name: "make lint", Passed: true, Log: "lint clean"},
		}
		if !reflect.DeepEqual(got.Gates, wantGates) {
			t.Fatalf("gates = %+v\nwant %+v", got.Gates, wantGates)
		}
		wantCalls := [][]string{argvConfig, argvShallow, argvHead, argvStatus, argvEmptyTree, argvTreeStat, argvIndex, argvCount, argvSig, argvBody, argvMerge,
			argvReadMerge, argvClean, argvReadTip}
		if !reflect.DeepEqual(r.calls, wantCalls) {
			t.Fatalf("calls = %q\nwant %q", r.calls, wantCalls)
		}
		if len(v.calls) != 1 || !reflect.DeepEqual(v.calls[0], verificationCriteria(commands)) {
			t.Fatalf("verifier calls = %+v", v.calls)
		}
	})

	// The commands judge the merged tree: a verifier that passes only on the
	// merge result (a defect main fixed) passes, one that passes only on the
	// branch as it stands (a change that breaks on main) refuses, and the
	// tip is checked out again either way.
	checkedOut := func(r *fakeProvenanceRunner) string {
		for i := len(r.calls) - 1; i >= 0; i-- {
			if c := r.calls[i]; len(c) > 3 && c[len(c)-4] == "read-tree" {
				return c[len(c)-1]
			}
		}
		return tip
	}
	for name, tc := range map[string]struct {
		passOn string
		want   bool
	}{
		"passes on the merge result only": {passOn: tree, want: true},
		"passes on the branch only":       {passOn: tip, want: false},
	} {
		t.Run("the commands run on the merged tree: "+name, func(t *testing.T) {
			r := &fakeProvenanceRunner{results: cleanResults()}
			v := &fakeLaneGateVerifier{}
			v.onVerify = func() ([]orchestration.ValidationResult, bool, error) {
				ok := checkedOut(r) == tc.passOn
				return []orchestration.ValidationResult{{Name: "make test", Passed: ok}, {Name: "make lint", Passed: ok}}, ok, nil
			}
			got, err := RunLaneVerifyGates(ctx, r, v, input())
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if got.Passed != tc.want {
				t.Fatalf("verdict = %+v, want passed=%v", got, tc.want)
			}
			if last := r.calls[len(r.calls)-1]; key(last) != key(argvReadTip) {
				t.Fatalf("last call = %q, want the tip checked out again", last)
			}
		})
	}

	t.Run("a merge result that cannot be checked out is an error before the verifier", func(t *testing.T) {
		res := cleanResults()
		res[key(argvReadMerge)] = &container.ExecResult{ExitCode: 128, Stderr: "fatal: unable to read tree"}
		v := passing()
		got, err := RunLaneVerifyGates(ctx, &fakeProvenanceRunner{results: res}, v, input())
		if err == nil || !strings.Contains(err.Error(), "check out merge result") || !reflect.DeepEqual(got, LaneVerdict{}) {
			t.Fatalf("verdict = %+v, err = %v", got, err)
		}
		if len(v.calls) != 0 {
			t.Fatal("verifier called on a tree that was not checked out")
		}
	})

	t.Run("a tip that cannot be put back is an error, even after a pass", func(t *testing.T) {
		boom := errors.New("container gone")
		r := &fakeProvenanceRunner{results: cleanResults(), errs: map[string]error{key(argvReadTip): boom}}
		got, err := RunLaneVerifyGates(ctx, r, passing(), input())
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "put tip") || !reflect.DeepEqual(got, LaneVerdict{}) {
			t.Fatalf("verdict = %+v, err = %v", got, err)
		}
	})

	// The clean removes what the verify commands left, before the tip is put
	// back; a clean that fails is an infrastructure error, and the tip is
	// put back all the same.
	for name, failing := range map[string]struct {
		res *container.ExecResult
		err error
	}{
		"exits non-zero": {res: &container.ExecResult{ExitCode: 1, Stderr: "warning: failed to remove out/"}},
		"cannot run":     {err: errors.New("container gone")},
	} {
		t.Run("a clean that "+name+" is an error and the tip is still put back", func(t *testing.T) {
			res := cleanResults()
			r := &fakeProvenanceRunner{results: res, errs: map[string]error{}}
			if failing.err != nil {
				r.errs[key(argvClean)] = failing.err
			} else {
				res[key(argvClean)] = failing.res
			}
			got, err := RunLaneVerifyGates(ctx, r, passing(), input())
			if err == nil || !strings.Contains(err.Error(), "clean the verify output") || !reflect.DeepEqual(got, LaneVerdict{}) {
				t.Fatalf("verdict = %+v, err = %v; want a clean error and the zero verdict", got, err)
			}
			if failing.err != nil && !errors.Is(err, failing.err) {
				t.Fatalf("err = %v, want it to wrap %v", err, failing.err)
			}
			n := len(r.calls)
			if n < 2 || key(r.calls[n-2]) != key(argvClean) || key(r.calls[n-1]) != key(argvReadTip) {
				t.Fatalf("calls end %q, want the clean then the tip checked out again", r.calls[max(0, n-2):])
			}
		})
	}

	t.Run("a clean and a verifier that both fail are both in the error", func(t *testing.T) {
		boom := errors.New("verifier down")
		cleanErr := errors.New("container gone")
		r := &fakeProvenanceRunner{results: cleanResults(), errs: map[string]error{key(argvClean): cleanErr}}
		got, err := RunLaneVerifyGates(ctx, r, &fakeLaneGateVerifier{err: boom}, input())
		if !errors.Is(err, boom) || !errors.Is(err, cleanErr) || !reflect.DeepEqual(got, LaneVerdict{}) {
			t.Fatalf("verdict = %+v, err = %v", got, err)
		}
		if last := r.calls[len(r.calls)-1]; key(last) != key(argvReadTip) {
			t.Fatalf("last call = %q, want the tip checked out again", last)
		}
	})

	t.Run("provenance refusal stops before merge-tree", func(t *testing.T) {
		res := cleanResults()
		res[key(argvStatus)] = &container.ExecResult{Stdout: " M pkg/x.go\n"}
		r := &fakeProvenanceRunner{results: res}
		v := passing()
		got, err := RunLaneVerifyGates(ctx, r, v, input())
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if got.Passed || got.Gate != LaneGateProvenance || got.Check != string(LaneProvenanceCleanClone) || got.MainSHA != mainSHA {
			t.Fatalf("verdict = %+v", got)
		}
		if len(got.Gates) != 1 || got.Gates[0].Passed || !strings.HasPrefix(got.Gates[0].Log, "clean_clone at ") {
			t.Fatalf("gates = %+v", got.Gates)
		}
		for _, c := range r.calls {
			if key(c) == key(argvMerge) {
				t.Fatal("merge-tree ran after a provenance refusal")
			}
			if key(c) == key(argvClean) {
				t.Fatal("the clone was cleaned after a provenance refusal")
			}
		}
		if len(v.calls) != 0 {
			t.Fatal("verifier called after a provenance refusal")
		}
	})

	t.Run("merge-tree conflict stops before the verifier", func(t *testing.T) {
		res := cleanResults()
		res[key(argvMerge)] = &container.ExecResult{ExitCode: 1, Stdout: tree + "\npkg/a.go\npkg/b.go\n"}
		v := passing()
		got, err := RunLaneVerifyGates(ctx, &fakeProvenanceRunner{results: res}, v, input())
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if got.Passed || got.Gate != LaneGateMergeTree || got.Check != "conflict" || got.MainSHA != mainSHA {
			t.Fatalf("verdict = %+v", got)
		}
		if got.Detail != "conflicts: pkg/a.go, pkg/b.go" {
			t.Fatalf("detail = %q", got.Detail)
		}
		if len(got.Gates) != 2 || got.Gates[1].Log != got.Detail || got.Gates[1].Passed {
			t.Fatalf("gates = %+v", got.Gates)
		}
		if len(v.calls) != 0 {
			t.Fatal("verifier called after a merge conflict")
		}
	})

	t.Run("a failed second command refuses with both logs", func(t *testing.T) {
		v := &fakeLaneGateVerifier{passed: false, results: []orchestration.ValidationResult{
			{Name: "make test", Passed: true, Message: "ok all tests"},
			{Name: "make lint", Passed: false, ExitCode: 2, Message: "lint failed", Details: "x.go:1: unused token " + secret},
		}}
		got, err := RunLaneVerifyGates(ctx, &fakeProvenanceRunner{results: cleanResults()}, v, input())
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		summary := verificationSummary(v.results[1])
		if got.Passed || got.Gate != LaneGateProjectVerify || got.Check != "make lint" || got.Detail != firstLine(summary) || got.MainSHA != mainSHA {
			t.Fatalf("verdict = %+v", got)
		}
		if len(got.Gates) != 4 || got.Gates[2].Name != "make test" || !got.Gates[2].Passed ||
			got.Gates[3].Name != "make lint" || got.Gates[3].Passed || got.Gates[3].ExitCode != 2 ||
			got.Gates[3].Log != summary {
			t.Fatalf("gates = %+v", got.Gates)
		}
		raw, _ := json.Marshal(got)
		if strings.Contains(string(raw), secret) {
			t.Fatalf("secret leaked into the verdict: %s", raw)
		}
	})

	for name, cmds := range map[string][]string{"nil": nil, "all blank": {"", "  "}} {
		t.Run("no commands refuses: "+name, func(t *testing.T) {
			in := input()
			in.Commands = cmds
			v := passing()
			got, err := RunLaneVerifyGates(ctx, &fakeProvenanceRunner{results: cleanResults()}, v, in)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if got.Passed || got.Gate != LaneGateProjectVerify || got.Check != "no_commands" {
				t.Fatalf("verdict = %+v", got)
			}
			if len(v.calls) != 0 {
				t.Fatal("verifier called with no commands")
			}
		})
	}

	t.Run("a runner error on rev-parse is an error", func(t *testing.T) {
		boom := errors.New("container gone")
		r := &fakeProvenanceRunner{results: cleanResults(), errs: map[string]error{key(argvHead): boom}}
		got, err := RunLaneVerifyGates(ctx, r, passing(), input())
		if !errors.Is(err, boom) || !reflect.DeepEqual(got, LaneVerdict{}) {
			t.Fatalf("verdict = %+v, err = %v", got, err)
		}
	})

	t.Run("merge-tree exit 128 is a LaneMergeTreeError", func(t *testing.T) {
		res := cleanResults()
		res[key(argvMerge)] = &container.ExecResult{ExitCode: 128, Stderr: "fatal: bad object"}
		v := passing()
		got, err := RunLaneVerifyGates(ctx, &fakeProvenanceRunner{results: res}, v, input())
		var me *LaneMergeTreeError
		if !errors.As(err, &me) || me.ExitCode != 128 || !reflect.DeepEqual(got, LaneVerdict{}) {
			t.Fatalf("verdict = %+v, err = %v", got, err)
		}
		if len(v.calls) != 0 {
			t.Fatal("verifier called after a merge-tree error")
		}
	})

	t.Run("a verifier error is an error", func(t *testing.T) {
		boom := errors.New("verifier down")
		v := &fakeLaneGateVerifier{err: boom}
		r := &fakeProvenanceRunner{results: cleanResults()}
		got, err := RunLaneVerifyGates(ctx, r, v, input())
		if !errors.Is(err, boom) || !reflect.DeepEqual(got, LaneVerdict{}) {
			t.Fatalf("verdict = %+v, err = %v", got, err)
		}
		if n := len(r.calls); key(r.calls[n-2]) != key(argvClean) || key(r.calls[n-1]) != key(argvReadTip) {
			t.Fatalf("calls end %q, want the clean then the tip checked out again after a verifier error", r.calls[n-2:])
		}
	})

	t.Run("passed with a short result list is an error", func(t *testing.T) {
		v := &fakeLaneGateVerifier{passed: true, results: []orchestration.ValidationResult{
			{Name: "make test", Passed: true},
		}}
		got, err := RunLaneVerifyGates(ctx, &fakeProvenanceRunner{results: cleanResults()}, v, input())
		if err == nil || !reflect.DeepEqual(got, LaneVerdict{}) {
			t.Fatalf("verdict = %+v, err = %v; want an error", got, err)
		}
	})

	t.Run("nil runner is refused", func(t *testing.T) {
		if _, err := RunLaneVerifyGates(ctx, nil, passing(), input()); err == nil {
			t.Fatal("want an error")
		}
	})

	t.Run("nil verifier is refused with no Exec", func(t *testing.T) {
		r := &fakeProvenanceRunner{results: cleanResults()}
		if _, err := RunLaneVerifyGates(ctx, r, nil, input()); err == nil || len(r.calls) != 0 {
			t.Fatalf("err = %v, calls = %q", err, r.calls)
		}
	})

	// Main is a commit the caller pinned on the forge: a ref, a branch name
	// or a short commit could name an older main in the lane's clone.
	for _, ref := range []string{"origin/main", "main", "5555555", "-x", "", "  "} {
		t.Run("main "+strconv.Quote(ref)+" refused", func(t *testing.T) {
			in := input()
			in.MainSHA = ref
			r := &fakeProvenanceRunner{results: cleanResults()}
			v := passing()
			if _, err := RunLaneVerifyGates(ctx, r, v, in); err == nil || len(r.calls) != 0 || len(v.calls) != 0 {
				t.Fatalf("err = %v, calls = %q", err, r.calls)
			}
		})
	}
}
