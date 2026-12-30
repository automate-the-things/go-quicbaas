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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestLaneProvenanceGit_FileModeIsCompared runs the pinned git on a real
// clone whose own config says core.filemode=false and proves status still
// reports a tracked file whose executable bit changed: the clean-clone
// check cannot be talked out of comparing modes by the clone's config.
func TestLaneProvenanceGit_FileModeIsCompared(t *testing.T) {
	for _, bin := range []string{laneEnvPath, laneGitPath} {
		if _, err := os.Stat(bin); err != nil {
			t.Skipf("%s not present: %v", bin, err)
		}
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(laneGitPath, append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test",
			"-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	file := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(file, []byte("echo hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "run.sh")
	git("commit", "-q", "-m", "one")
	git("config", "core.filemode", "false")
	if err := os.Chmod(file, 0o755); err != nil {
		t.Fatal(err)
	}
	if out := git("status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Fatalf("unpinned status = %q: the clone's config should hide the mode change, or this test proves nothing", out)
	}

	argv := laneProvenanceGit("status", "--porcelain=v1")
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	out, err := cmd.Output() // stdout only: git hints on stderr about the pinned graft file
	if err != nil {
		t.Fatalf("pinned status: %v", err)
	}
	if got := strings.TrimRight(string(out), "\n"); got != " M run.sh" {
		t.Fatalf("pinned status = %q, want the mode change reported", got)
	}
}
