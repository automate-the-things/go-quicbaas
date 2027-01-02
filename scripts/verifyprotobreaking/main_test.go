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

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/version"
	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

const (
	baseProto = `syntax = "proto3";
package fixture.v1;
import "pkg/api/grpc/proto/qrdbv1/authz.proto";
message Key {
  string name = 1;
  int32 size = 2;
}
`
	// brokenProto deletes field 2, a breaking change.
	brokenProto = `syntax = "proto3";
package fixture.v1;
import "pkg/api/grpc/proto/qrdbv1/authz.proto";
message Key {
  string name = 1;
}
`
	// addedProto adds field 3, a compatible change.
	addedProto = `syntax = "proto3";
package fixture.v1;
import "pkg/api/grpc/proto/qrdbv1/authz.proto";
message Key {
  string name = 1;
  int32 size = 2;
  string label = 3;
}
`
	authzProto = `syntax = "proto3";
package qrdb.v1;
message Permission { string name = 1; }
`
	fixtureBufYAML = "version: v1\nbreaking:\n  use:\n    - FILE\n"
)

// fakeBuf is a buf that checks the layout it is handed and reports a break
// when the two trees' protos differ in a deleted line.
const fakeBuf = `#!/bin/sh
[ "$1" = breaking ] && [ "$3" = --against ] || { echo "unexpected arguments: $*"; exit 3; }
for d in "$2" "$4"; do
  [ -f "$d/buf.yaml" ] || { echo "no buf.yaml in $d"; exit 4; }
  [ -f "$d/pkg/api/grpc/proto/qrdbv1/authz.proto" ] || { echo "no authz.proto in $d"; exit 4; }
done
diff "$4/api/proto/key.proto" "$2/api/proto/key.proto" | while IFS= read -r line; do
  case "$line" in
  "< "*)
    echo "$2/api/proto/key.proto:6:1:Previously present field \"2\" with name \"size\" on message \"Key\" was deleted."
    exit 100 ;;
  esac
done
`

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=fixture", "-c", "user.email=fixture@example.test",
		"-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fixtureRepo is a repository whose main holds baseProto, checked out on a
// branch off main; and a go-qrdb module directory holding authz.proto.
func fixtureRepo(t *testing.T, branch string) (repo, qrdb string) {
	t.Helper()
	repo, qrdb = t.TempDir(), t.TempDir()
	put(t, filepath.Join(qrdb, qrdbAuthz), authzProto)
	gitRun(t, repo, "init", "-q", "-b", branch)
	put(t, filepath.Join(repo, "buf.yaml"), fixtureBufYAML)
	put(t, filepath.Join(repo, "api/proto/key.proto"), baseProto)
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "base")
	return repo, qrdb
}

func fakeBufPath(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "buf")
	put(t, path, fakeBuf)
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func runTool(t *testing.T, repo string, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := run(args, repo, &out, &out)
	return code, out.String()
}

// TestRun_BufAbsentFails checks that a tree without buf fails the check
// (exit 2) instead of skipping it.
func TestRun_BufAbsentFails(t *testing.T) {
	repo, qrdb := fixtureRepo(t, "main")
	code, out := runTool(t, repo, "-buf", filepath.Join(t.TempDir(), "no-buf"), "-qrdb-dir", qrdb)
	if code != gate.ExitToolError || !strings.Contains(out, "required input buf") {
		t.Fatalf("exit %d, want %d naming buf; output:\n%s", code, gate.ExitToolError, out)
	}
}

// TestRun_MissingInputsFail checks that the check refuses to run without the
// go-qrdb protos or a baseline.
func TestRun_MissingInputsFail(t *testing.T) {
	buf := fakeBufPath(t)
	t.Run("no qrdb dir", func(t *testing.T) {
		repo, _ := fixtureRepo(t, "main")
		code, out := runTool(t, repo, "-buf", buf)
		if code != gate.ExitToolError || !strings.Contains(out, "-qrdb-dir") {
			t.Fatalf("exit %d, want %d; output:\n%s", code, gate.ExitToolError, out)
		}
	})
	t.Run("qrdb dir without authz.proto", func(t *testing.T) {
		repo, _ := fixtureRepo(t, "main")
		code, out := runTool(t, repo, "-buf", buf, "-qrdb-dir", t.TempDir())
		if code != gate.ExitToolError || !strings.Contains(out, qrdbAuthz) {
			t.Fatalf("exit %d, want %d; output:\n%s", code, gate.ExitToolError, out)
		}
	})
	t.Run("no baseline", func(t *testing.T) {
		repo, qrdb := fixtureRepo(t, "work")
		code, out := runTool(t, repo, "-buf", buf, "-qrdb-dir", qrdb)
		if code != gate.ExitToolError || !strings.Contains(out, "no baseline") {
			t.Fatalf("exit %d, want %d; output:\n%s", code, gate.ExitToolError, out)
		}
	})
	t.Run("a baseline that does not exist", func(t *testing.T) {
		repo, qrdb := fixtureRepo(t, "main")
		code, out := runTool(t, repo, "-buf", buf, "-qrdb-dir", qrdb, "-base", "no-such-ref")
		if code != gate.ExitToolError {
			t.Fatalf("exit %d, want %d; output:\n%s", code, gate.ExitToolError, out)
		}
	})
}

// TestRun_BreakingChangeFails drives the check with a buf that diffs the two
// trees it is handed: the branch's deleted field fails against main's merge
// base, an added field passes.
func TestRun_BreakingChangeFails(t *testing.T) {
	buf := fakeBufPath(t)
	for _, c := range []struct {
		name, proto string
		want        int
	}{
		{"unchanged", baseProto, gate.ExitClean},
		{"field added", addedProto, gate.ExitClean},
		{"field deleted", brokenProto, gate.ExitFindings},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, qrdb := fixtureRepo(t, "main")
			gitRun(t, repo, "checkout", "-q", "-b", "change")
			put(t, filepath.Join(repo, "api/proto/key.proto"), c.proto)
			gitRun(t, repo, "commit", "-q", "--allow-empty", "-am", "change")
			code, out := runTool(t, repo, "-buf", buf, "-qrdb-dir", qrdb)
			if code != c.want {
				t.Fatalf("exit %d, want %d; output:\n%s", code, c.want, out)
			}
			if c.want == gate.ExitFindings && !strings.Contains(out, "api/proto/key.proto:6:1:Previously present field") {
				t.Errorf("output does not name the break by its repository path:\n%s", out)
			}
		})
	}
}

// TestResolveBase_MergeCommitFirstParent checks the baseline of a checkout
// with no main, as a pull request's merge ref is: the merge commit's first
// parent, the base branch's tip.
// TestRun_MainComparesWithItsFirstParent checks a run on main itself (a push,
// or a dispatch on main), where the merge base of HEAD and main is HEAD: a
// field the last commit removed is found, from a full clone and from one two
// commits deep. A clone one commit deep has nothing to compare with and exits 2
// naming the commit it lacks.
func TestRun_MainComparesWithItsFirstParent(t *testing.T) {
	buf := fakeBufPath(t)
	origin, qrdb := fixtureRepo(t, "main")
	first, err := git(origin, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(origin, "api/proto/key.proto"), brokenProto)
	gitRun(t, origin, "commit", "-q", "-am", "remove a field")

	for _, c := range []struct {
		name  string
		clone []string
		want  int
		says  string
	}{
		{"full clone", nil, gate.ExitFindings, "Previously present field"},
		{"two commits deep", []string{"--depth=2"}, gate.ExitFindings, "Previously present field"},
		{"one commit deep", []string{"--depth=1"}, gate.ExitToolError, first},
	} {
		t.Run(c.name, func(t *testing.T) {
			clone := filepath.Join(t.TempDir(), "clone")
			gitRun(t, origin, append(append([]string{"clone", "-q"}, c.clone...), "file://"+origin, clone)...)
			code, out := runTool(t, clone, "-buf", buf, "-qrdb-dir", qrdb)
			if code != c.want || !strings.Contains(out, c.says) {
				t.Fatalf("exit %d, want %d and output with %q; output:\n%s", code, c.want, c.says, out)
			}
		})
	}
}

// TestResolveBase_FirstCommitOfMain checks that a main of one commit, which has
// no parent anywhere, is an error and never its own baseline.
func TestResolveBase_FirstCommitOfMain(t *testing.T) {
	repo, _ := fixtureRepo(t, "main")
	if base, err := resolveBase(repo); err == nil {
		t.Fatalf("baseline %s for a repository of one commit, want an error", base)
	}
}

func TestResolveBase_MergeCommitFirstParent(t *testing.T) {
	repo, _ := fixtureRepo(t, "trunk")
	gitRun(t, repo, "checkout", "-q", "-b", "side")
	put(t, filepath.Join(repo, "api/proto/key.proto"), addedProto)
	gitRun(t, repo, "commit", "-q", "-am", "side")
	gitRun(t, repo, "checkout", "-q", "trunk")
	put(t, filepath.Join(repo, "other.txt"), "x\n")
	gitRun(t, repo, "add", "other.txt")
	gitRun(t, repo, "commit", "-q", "-m", "trunk moves")
	trunk, err := git(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "merge", "-q", "--no-ff", "-m", "merge", "side")

	got, err := resolveBase(repo)
	if err != nil {
		t.Fatalf("resolveBase: %v", err)
	}
	if got != trunk {
		t.Fatalf("baseline %s, want the first parent %s", got, trunk)
	}
}

// bufDir is BUF_DIR of the Makefile, where `make proto-breaking` keeps the buf
// it installs.
const bufDir = "../../.tmp/tools"

// realBuf is the buf on PATH; else the one `make proto-breaking` keeps, when it
// is at the pinned version; else that version installed for this test. It fails
// t when none of them works.
func realBuf(t *testing.T) string {
	t.Helper()
	if buf, err := exec.LookPath("buf"); err == nil {
		return buf
	}
	pins, err := version.Toolchain()
	if err != nil {
		t.Fatal(err)
	}
	pin := pins["BUF_VERSION"]
	if pin == "" {
		t.Fatal("pkg/version/toolchain.mk has no BUF_VERSION")
	}
	kept, err := filepath.Abs(filepath.Join(bufDir, "buf"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(kept, "--version").Output(); err == nil && "v"+strings.TrimSpace(string(out)) == pin {
		return kept
	}
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "go", "install", "github.com/bufbuild/buf/cmd/buf@"+pin)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOBIN="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("buf is not on PATH and installing buf %s failed: %v\n%s", pin, err, out)
	}
	return filepath.Join(dir, "buf")
}

// TestRun_RealBuf runs the check with buf itself: a deleted field fails, an
// added one passes.
func TestRun_RealBuf(t *testing.T) {
	buf := realBuf(t)
	for _, c := range []struct {
		name, proto string
		want        int
	}{
		{"field added", addedProto, gate.ExitClean},
		{"field deleted", brokenProto, gate.ExitFindings},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, qrdb := fixtureRepo(t, "main")
			gitRun(t, repo, "checkout", "-q", "-b", "change")
			put(t, filepath.Join(repo, "api/proto/key.proto"), c.proto)
			gitRun(t, repo, "commit", "-q", "--allow-empty", "-am", "change")
			code, out := runTool(t, repo, "-buf", buf, "-qrdb-dir", qrdb)
			if code != c.want {
				t.Fatalf("exit %d, want %d; output:\n%s", code, c.want, out)
			}
		})
	}
}
