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

package softwarefactoryworker

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// check-toolchain-currency.sh reads Node's newest release from the dist
// index, which lists the newest entry first and may start with prereleases.
// These tests drive `--latest node:` over fixture indexes, offline, through
// NODE_DIST_INDEX.
const toolchainCurrencyScript = "check-toolchain-currency.sh"

// writeNodeIndex writes a dist index shaped like nodejs.org/dist/index.json
// listing versions newest first, and returns its file:// URL.
func writeNodeIndex(t *testing.T, versions ...string) string {
	t.Helper()
	entries := make([]string, 0, len(versions))
	for _, v := range versions {
		entries = append(entries, `{"version":"`+v+`","date":"2026-11-01","files":["linux-x64"],"npm":"11.6.2","lts":false,"security":false}`)
	}
	path := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(path, []byte("[\n"+strings.Join(entries, ",\n")+"\n]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return "file://" + path
}

// latestNode runs `--latest node:` against index and returns its exit code
// and output.
func latestNode(t *testing.T, index string) (int, string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", toolchainCurrencyScript, "--latest", "node:")
	cmd.Env = append(os.Environ(), "NODE_DIST_INDEX="+index)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("running %s: %v\n%s", toolchainCurrencyScript, err, out)
	}
	return exitErr.ExitCode(), string(out)
}

func TestToolchainCurrency_NodeSkipsPrereleases(t *testing.T) {
	index := writeNodeIndex(t, "v27.0.0-alpha.2", "v27.0.0-alpha.1", "v26.3.0", "v26.2.1", "v24.11.0")
	code, out := latestNode(t, index)
	if code != 0 {
		t.Fatalf("an index with stable releases exited %d, want 0:\n%s", code, out)
	}
	if got := strings.TrimSpace(out); got != "v26.3.0" {
		t.Fatalf("latest Node is %q, want the first stable release v26.3.0", got)
	}
}

func TestToolchainCurrency_NodeTakesTheFirstStableRelease(t *testing.T) {
	code, out := latestNode(t, writeNodeIndex(t, "v26.3.0", "v26.2.1"))
	if code != 0 || strings.TrimSpace(out) != "v26.3.0" {
		t.Fatalf("an index led by a stable release exited %d with %q, want 0 with v26.3.0", code, out)
	}
}

func TestToolchainCurrency_NodeWithNoStableReleaseFails(t *testing.T) {
	for name, index := range map[string]string{
		"only prereleases": writeNodeIndex(t, "v27.0.0-rc.1", "v27.0.0-alpha.1"),
		"empty":            writeNodeIndex(t),
		"missing":          "file://" + filepath.Join(t.TempDir(), "absent.json"),
	} {
		code, out := latestNode(t, index)
		if code == 0 {
			t.Errorf("an index with %s exited 0, want a failure:\n%s", name, out)
			continue
		}
		if strings.Contains(out, "v27") {
			t.Errorf("an index with %s printed a prerelease:\n%s", name, out)
		}
	}
}
