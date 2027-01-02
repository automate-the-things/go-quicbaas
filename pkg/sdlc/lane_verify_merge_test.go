package sdlc

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// fakeLaneRunner records every argv it is asked to run and answers with a
// canned result.
type fakeLaneRunner struct {
	result *orchestration.ExecResult
	err    error
	calls  [][]string
}

func (f *fakeLaneRunner) Exec(_ context.Context, cmd []string) (*orchestration.ExecResult, error) {
	f.calls = append(f.calls, append([]string(nil), cmd...))
	return f.result, f.err
}

func TestSF_VG_03_MergeTree(t *testing.T) {
	const (
		base     = "main"
		tip40    = "0123456789abcdef0123456789abcdef01234567"
		tip64    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		tree     = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
		leakTok  = "ghp_" + "ABCDEFGHIJKLMNOPQRSTUVWXYZ" + "012345" // split so a secret scanner does not flag the fixture
		runnerEr = "container gone"
	)
	errRunner := errors.New(runnerEr)

	tests := []struct {
		name        string
		base, tip   string
		result      *orchestration.ExecResult
		runErr      error
		want        LaneMergeTreeVerdict
		wantErr     bool
		wantErrIs   error
		wantTyped   bool
		wantInErr   []string
		wantNotErr  []string
		wantNoExec  bool
		wantExitErr int
	}{
		{
			name:   "clean merge with 40-char tip",
			base:   base,
			tip:    tip40,
			result: &orchestration.ExecResult{ExitCode: 0, Stdout: tree + "\n"},
			want:   LaneMergeTreeVerdict{Clean: true, Tree: tree},
		},
		{
			name:   "clean merge with 64-char tip",
			base:   base,
			tip:    tip64,
			result: &orchestration.ExecResult{ExitCode: 0, Stdout: tree + "\n"},
			want:   LaneMergeTreeVerdict{Clean: true, Tree: tree},
		},
		{
			name:   "conflict lists paths in order, blank lines dropped",
			base:   base,
			tip:    tip40,
			result: &orchestration.ExecResult{ExitCode: 1, Stdout: tree + "\npkg/b.go\n\npkg/a.go\n\n"},
			want: LaneMergeTreeVerdict{
				Clean:     false,
				Tree:      tree,
				Conflicts: []string{"pkg/b.go", "pkg/a.go"},
			},
		},
		{
			name:        "git failure is a typed error with exit code and redacted stderr",
			base:        base,
			tip:         tip40,
			result:      &orchestration.ExecResult{ExitCode: 128, Stderr: "fatal: auth failed token=" + leakTok + " " + leakTok},
			wantErr:     true,
			wantTyped:   true,
			wantExitErr: 128,
			wantInErr:   []string{"128", "fatal: auth failed"},
			wantNotErr:  []string{leakTok},
		},
		{
			name:       "runner error is wrapped",
			base:       base,
			tip:        tip40,
			runErr:     errRunner,
			wantErr:    true,
			wantErrIs:  errRunner,
			wantInErr:  []string{runnerEr},
			wantNoExec: false,
		},
		{name: "short tip refused", base: base, tip: "0123456", wantErr: true, wantNoExec: true},
		{name: "non-hex tip refused", base: base, tip: "z123456789abcdef0123456789abcdef01234567", wantErr: true, wantNoExec: true},
		{name: "blank tip refused", base: base, tip: "  ", wantErr: true, wantNoExec: true},
		{name: "option-like tip refused", base: base, tip: "--output=/tmp/x", wantErr: true, wantNoExec: true},
		{name: "blank base refused", base: " ", tip: tip40, wantErr: true, wantNoExec: true},
		{name: "dash base refused", base: "-c", tip: tip40, wantErr: true, wantNoExec: true},
		{name: "option base refused", base: "--upload-pack=x", tip: tip40, wantErr: true, wantNoExec: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeLaneRunner{result: tc.result, err: tc.runErr}
			got, err := VerifyLaneMergeTree(context.Background(), runner, tc.base, tc.tip)

			if tc.wantNoExec {
				if len(runner.calls) != 0 {
					t.Fatalf("Exec called %d times for refused input, want 0", len(runner.calls))
				}
			} else {
				if len(runner.calls) != 1 {
					t.Fatalf("Exec called %d times, want 1", len(runner.calls))
				}
				wantArgv := []string{"/usr/bin/env", "-u", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
					"GIT_CONFIG_COUNT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE=/dev/null", "LC_ALL=C", "/usr/bin/git", "--no-replace-objects",
					"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.filemode=true",
					"merge-tree", "--write-tree", "--name-only", "--no-messages", tc.base, tc.tip}
				if !reflect.DeepEqual(runner.calls[0], wantArgv) {
					t.Fatalf("argv = %q, want %q", runner.calls[0], wantArgv)
				}
			}

			if tc.wantErr {
				if err == nil {
					t.Fatalf("err = nil, want error (verdict %+v)", got)
				}
				if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("errors.Is(%v, runner error) = false", err)
				}
				if tc.wantTyped {
					var mte *LaneMergeTreeError
					if !errors.As(err, &mte) {
						t.Fatalf("err %T is not *LaneMergeTreeError", err)
					}
					if mte.ExitCode != tc.wantExitErr {
						t.Fatalf("ExitCode = %d, want %d", mte.ExitCode, tc.wantExitErr)
					}
				}
				for _, s := range tc.wantInErr {
					if !strings.Contains(err.Error(), s) {
						t.Fatalf("error %q does not contain %q", err.Error(), s)
					}
				}
				for _, s := range tc.wantNotErr {
					if strings.Contains(err.Error(), s) {
						t.Fatalf("error %q leaks %q", err.Error(), s)
					}
				}
				if got.Clean {
					t.Fatalf("verdict Clean on error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("verdict = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSF_VG_03_MergeTreeNilRunner(t *testing.T) {
	_, err := VerifyLaneMergeTree(context.Background(), nil, "main", "0123456789abcdef0123456789abcdef01234567")
	if err == nil {
		t.Fatal("nil runner: err = nil, want error")
	}
}

func TestSF_VG_03_MergeTreeNilResult(t *testing.T) {
	runner := &fakeLaneRunner{}
	_, err := VerifyLaneMergeTree(context.Background(), runner, "main", "0123456789abcdef0123456789abcdef01234567")
	if err == nil {
		t.Fatal("nil result: err = nil, want error")
	}
}
