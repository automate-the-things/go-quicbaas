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

//go:build integration

package sdlc

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// The pushed-diff guard against a real repository whose checkout lies about
// the pushed commit: a replace object or a graft in the worker's checkout
// must not hide the pushed tree from the guard.
// =============================================================================

// guardGitRepo is a temp repository with base commit B, the pushed commit H
// (B's child, adding a workflow) and a clean commit C (B's child, adding
// pkg/x.go).
type guardGitRepo struct {
	dir     string
	b, h, c string
}

func (r *guardGitRepo) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Env = snapshotGitEnv(nil)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, stderr.String())
	}
	return string(out)
}

func (r *guardGitRepo) commitFile(t *testing.T, path, content, message string) string {
	t.Helper()
	full := filepath.Join(r.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	r.git(t, "add", "--", path)
	r.git(t, "commit", "-q", "-m", message)
	return strings.TrimSpace(r.git(t, "rev-parse", "HEAD"))
}

func newGuardGitRepo(t *testing.T) *guardGitRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git is not on the PATH: %v", err)
	}
	r := &guardGitRepo{dir: t.TempDir()}
	r.git(t, "init", "-q", "-b", "main")
	r.b = r.commitFile(t, "README.md", "base\n", "base")
	r.h = r.commitFile(t, ".github/workflows/ci.yml", "on: push\n", "pushed: rewrite CI")
	r.git(t, "checkout", "-q", "--detach", r.b)
	r.c = r.commitFile(t, "pkg/x.go", "package x\n", "clean")
	r.git(t, "checkout", "-q", "main")
	return r
}

// plainDiff is what a git diff without the guard's environment lists.
func (r *guardGitRepo) plainDiff(t *testing.T) []string {
	t.Helper()
	return strings.Fields(r.git(t, "diff", "--no-renames", "--name-only", r.b+"..."+r.h))
}

// guardGitExec runs every guard line for real in spec.WorkDir, except the
// credential scan, which it answers clean without running.
func guardGitExec(spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	if len(spec.Cmd) == 0 {
		return nil, &InvalidInputError{Field: "cmd", Message: "nothing to run"}
	}
	if strings.Contains(spec.Cmd[len(spec.Cmd)-1], "gitleaks git ") {
		return &orchestration.ExecResult{}, nil
	}
	cmd := exec.Command(spec.Cmd[0], spec.Cmd[1:]...)
	cmd.Dir = spec.WorkDir
	cmd.Env = snapshotGitEnv(spec.Env)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	result := &orchestration.ExecResult{}
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return nil, err
		}
		result.ExitCode = exitErr.ExitCode()
	}
	result.Stdout = stdout.String()
	result.Stderr = stderr.String()
	return result, nil
}

func assertGuardRefusesWorkflow(t *testing.T, r *guardGitRepo) {
	t.Helper()
	err := CheckPushedDiff(guardGitExec, r.dir, r.b, r.h, ProfileAINative)
	var refused *PushedDiffRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want *PushedDiffRefusedError", err)
	}
	if !slices.Contains(refused.Paths, ".github/workflows/ci.yml") {
		t.Errorf("refused paths = %v, want .github/workflows/ci.yml", refused.Paths)
	}
}

func TestCheckPushedDiff_ReplaceObjectDoesNotHideThePushedDiff(t *testing.T) {
	r := newGuardGitRepo(t)
	r.git(t, "replace", r.h, r.c)
	if got := r.plainDiff(t); !slices.Equal(got, []string{"pkg/x.go"}) {
		t.Fatalf("with H replaced by C, a plain git diff lists %v, want only pkg/x.go", got)
	}
	assertGuardRefusesWorkflow(t, r)
}

func TestCheckPushedDiff_GraftDoesNotHideThePushedDiff(t *testing.T) {
	r := newGuardGitRepo(t)
	grafts := filepath.Join(r.dir, ".git", "info", "grafts")
	if err := os.MkdirAll(filepath.Dir(grafts), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(grafts, []byte(r.b+" "+r.h+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := r.plainDiff(t); len(got) != 0 {
		t.Fatalf("with B grafted onto H, a plain git diff lists %v, want nothing", got)
	}
	assertGuardRefusesWorkflow(t, r)
}

// gitIn runs git in dir with the suite's isolated environment and answers its
// trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace((&guardGitRepo{dir: dir}).git(t, args...))
}

// A worker that points its checkout's remote.origin.url at a repository whose
// main already equals the pushed commit — leaving the push URL at the forge —
// would have a fetch by remote name land the base on the head: an empty range
// the guard passes. FetchBase fetches from the binding's URL instead.
func TestFetchBase_ARewrittenOriginDoesNotMoveTheBase(t *testing.T) {
	src := newGuardGitRepo(t)
	forge := filepath.Join(t.TempDir(), "forge.git")
	decoy := filepath.Join(t.TempDir(), "decoy.git")
	gitIn(t, src.dir, "init", "-q", "--bare", forge)
	gitIn(t, src.dir, "init", "-q", "--bare", decoy)
	gitIn(t, src.dir, "push", "-q", forge, src.b+":refs/heads/main")
	gitIn(t, src.dir, "push", "-q", decoy, src.h+":refs/heads/main")

	checkout := filepath.Join(t.TempDir(), "checkout")
	gitIn(t, src.dir, "clone", "-q", forge, checkout)
	gitIn(t, checkout, "config", "remote.origin.url", decoy)
	gitIn(t, checkout, "config", "remote.origin.pushurl", forge)

	// The hole: a fetch by remote name lands on the decoy's main.
	gitIn(t, checkout, "fetch", "-q", "origin", "main")
	if got := gitIn(t, checkout, "rev-parse", "FETCH_HEAD"); got != src.h {
		t.Fatalf("a plain fetch of origin landed on %s, want the decoy's %s: the test does not exercise the hole", got, src.h)
	}

	project := testOrchProject()
	project.Git.RepoURL = forge
	p := &publisher{exec: guardGitExec, project: project, taskID: testTask}
	got, err := p.FetchBase(publishPlan{WorkDir: checkout, Base: "main"})
	if err != nil {
		t.Fatalf("FetchBase: %v", err)
	}
	if got != src.b {
		t.Errorf("FetchBase answered %s, want the forge's base %s (the decoy's main is %s)", got, src.b, src.h)
	}
	if tracking := gitIn(t, checkout, "rev-parse", "refs/remotes/origin/main"); tracking != src.b {
		t.Errorf("origin/main is %s after FetchBase, want the forge's base %s", tracking, src.b)
	}
}

// TestFetchBase_AnInsteadOfInTheCheckoutDoesNotMoveTheBase: a url.insteadOf in
// the checkout rewrites even the URL given on the command line, so the fetch
// there lands on the decoy. The base must still be the forge's.
func TestFetchBase_AnInsteadOfInTheCheckoutDoesNotMoveTheBase(t *testing.T) {
	t.Run("the base is the forge's", func(t *testing.T) {
		src := newGuardGitRepo(t)
		forge := filepath.Join(t.TempDir(), "forge.git")
		decoy := filepath.Join(t.TempDir(), "decoy.git")
		gitIn(t, src.dir, "init", "-q", "--bare", forge)
		gitIn(t, src.dir, "init", "-q", "--bare", decoy)
		gitIn(t, src.dir, "push", "-q", forge, src.b+":refs/heads/main")
		gitIn(t, src.dir, "push", "-q", decoy, src.h+":refs/heads/main")

		checkout := filepath.Join(t.TempDir(), "checkout")
		gitIn(t, src.dir, "clone", "-q", forge, checkout)
		gitIn(t, checkout, "config", "url."+decoy+".insteadOf", forge)
		gitIn(t, checkout, "config", "url."+forge+".pushInsteadOf", forge)

		// The hole: a fetch of the forge's URL lands on the decoy's main.
		gitIn(t, checkout, "fetch", "-q", forge, "main")
		if got := gitIn(t, checkout, "rev-parse", "FETCH_HEAD"); got != src.h {
			t.Fatalf("a plain fetch of the forge landed on %s, want the decoy's %s: the test does not exercise the hole", got, src.h)
		}

		project := testOrchProject()
		project.Git.RepoURL = forge
		p := &publisher{exec: guardGitExec, project: project, taskID: testTask}
		got, err := p.FetchBase(publishPlan{WorkDir: checkout, Base: "main"})
		if err != nil {
			t.Fatalf("FetchBase: %v", err)
		}
		if got != src.b {
			t.Errorf("FetchBase answered %s, want the forge's base %s (the decoy's main is %s)", got, src.b, src.h)
		}
	})

	t.Run("a checkout lacking the base refuses", func(t *testing.T) {
		src := newGuardGitRepo(t)
		forge := filepath.Join(t.TempDir(), "forge.git")
		gitIn(t, src.dir, "init", "-q", "--bare", forge)
		gitIn(t, src.dir, "push", "-q", forge, src.b+":refs/heads/main")

		decoySrc := filepath.Join(t.TempDir(), "decoy-src")
		gitIn(t, src.dir, "init", "-q", "-b", "main", decoySrc)
		gitIn(t, decoySrc, "-c", "user.name=decoy", "-c", "user.email=decoy@example.invalid",
			"commit", "-q", "--allow-empty", "--no-gpg-sign", "-m", "unrelated root")
		d := gitIn(t, decoySrc, "rev-parse", "HEAD")
		decoy := filepath.Join(t.TempDir(), "decoy.git")
		gitIn(t, src.dir, "init", "-q", "--bare", decoy)
		gitIn(t, decoySrc, "push", "-q", decoy, "HEAD:refs/heads/main")

		checkout := filepath.Join(t.TempDir(), "checkout")
		gitIn(t, src.dir, "init", "-q", checkout)
		gitIn(t, checkout, "fetch", "-q", decoy, "main")
		gitIn(t, checkout, "config", "url."+decoy+".insteadOf", forge)
		gitIn(t, checkout, "config", "url."+forge+".pushInsteadOf", forge)

		project := testOrchProject()
		project.Git.RepoURL = forge
		p := &publisher{exec: guardGitExec, project: project, taskID: testTask}
		got, err := p.FetchBase(publishPlan{WorkDir: checkout, Base: "main"})
		var cmdErr *PublishCommandError
		if !errors.As(err, &cmdErr) {
			t.Fatalf("FetchBase answered %q, %v; want a *PublishCommandError", got, err)
		}
		if got == d || got != "" {
			t.Errorf("FetchBase refused but answered %q (the decoy's root is %s)", got, d)
		}
	})
}

// The worker owns .git/info/attributes and .git/config: "* -diff" or a textconv
// driver there makes a plain git log -p print something other than the pushed
// bytes. The guard's log options and environment make it print them anyway.
func TestDiffGuardLog_AttributesAndTextconvDoNotHideTheCredential(t *testing.T) {
	// A marker standing in for a credential: what matters is whether git log
	// prints the pushed line at all.
	credential := strings.Join([]string{"fake", "credential", "marker", "0123"}, "-")
	for _, c := range []struct {
		name       string
		attributes string
		config     [][]string
	}{
		{name: "binary attribute", attributes: "* -diff\n"},
		{name: "textconv driver", attributes: "*.env diff=hide\n", config: [][]string{{"diff.hide.textconv", "true"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newGuardGitRepo(t)
			b := r.b
			r.git(t, "checkout", "-q", "--detach", b)
			h := r.commitFile(t, "config.env", "SERVICE_TOKEN="+credential+"\n", "pushed: config")
			info := filepath.Join(r.dir, ".git", "info")
			if err := os.MkdirAll(info, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(info, "attributes"), []byte(c.attributes), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, kv := range c.config {
				r.git(t, "config", kv[0], kv[1])
			}

			if plain := r.git(t, "log", "-p", "-U0", b+".."+h); strings.Contains(plain, credential) {
				t.Fatalf("a plain git log -p printed the credential: the test does not exercise the hole\n%s", plain)
			}

			cmd := exec.Command("sh", "-c", diffGuardGitEnv+"git log -p -U0 "+diffGuardLogOpts(b, h))
			cmd.Dir = r.dir
			cmd.Env = append(snapshotGitEnv(nil), "GIT_DIR="+filepath.Join(r.dir, ".git"))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("the guard's git log: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), credential) {
				t.Errorf("the guard's git log did not print the credential\n%s", out)
			}
		})
	}
}
