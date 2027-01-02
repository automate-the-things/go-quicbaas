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
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// probeGitleaks stands in for the scanner, which only the image carries: it
// reports the shape of token credentialsHookProbe plants.
const probeGitleaks = `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in --report-path) report=$2;; --log-opts=*) opts=${1#--log-opts=};; esac
  shift
done
git log -p $opts | grep -q 'gh[p]_[0-9a-f]\{36\}' || exit 0
echo '[{"File":"src/notes.txt","StartLine":1,"RuleID":"stand-in"}]' > "$report"
exit 1
`

// runHookProbe runs one hook's probe against this checkout's scripts, installed
// in a directory of the test's that the script then names for the image's. A
// script in replaced is installed in place of the real one; system is the
// system git configuration.
func runHookProbe(t *testing.T, script, system string, replaced map[string]string) (string, error) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	hooks, guard, bin := filepath.Join(root, "hooks"), filepath.Join(root, "guard"), filepath.Join(root, "bin")
	for _, dir := range []string{hooks, guard, bin} {
		require.NoError(t, os.Mkdir(dir, 0o755))
	}
	for _, name := range []string{"common.sh", "protected-paths.sh", "credentials.sh", "format-lint.sh", "tests-locked.sh", "pre-commit"} {
		content, readErr := os.ReadFile(filepath.Join("hooks", name))
		require.NoError(t, readErr)
		content = bytes.Replace(content, []byte("guard=/etc/quicbaas/gitleaks\n"), []byte("guard="+guard+"\n"), 1)
		if stub, ok := replaced[name]; ok {
			content = []byte(stub)
		}
		require.NoError(t, os.WriteFile(filepath.Join(hooks, name), content, 0o755))
	}
	for _, name := range []string{"gitleaks.toml", ".gitleaksignore"} {
		require.NoError(t, os.WriteFile(filepath.Join(guard, name), nil, 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gitleaks"), []byte(probeGitleaks), 0o755))
	for _, name := range RepositoryHooks {
		require.NoError(t, os.Symlink("pre-commit", filepath.Join(hooks, name)))
	}
	gitconfig := filepath.Join(root, "gitconfig")
	require.NoError(t, os.WriteFile(gitconfig, []byte(system), 0o644))

	require.Contains(t, script, "hooks="+HooksDir+"\n")
	cmd := exec.CommandContext(t.Context(), "sh", "-ec", strings.ReplaceAll(script, HooksDir, hooks))
	cmd.Dir = root
	cmd.Env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + root, "TMPDIR=" + root,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=" + gitconfig,
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestHookProbes_JudgeEachHook runs each hook's probe as the image gate does:
// it passes with the real hook, and it fails and names the hook when the hook
// lets everything through, refuses every task, or cannot run.
func TestHookProbes_JudgeEachHook(t *testing.T) {
	for hook, script := range map[string]string{
		"protected-paths": protectedPathsHookProbe,
		"credentials":     credentialsHookProbe,
		"format-lint":     formatLintHookProbe,
		"tests-locked":    testsLockedHookProbe,
	} {
		t.Run(hook, func(t *testing.T) {
			out, err := runHookProbe(t, script, "", nil)
			require.NoError(t, err, out)
			out, err = runHookProbe(t, script, "[core]\n\thooksPath = /somewhere\n", nil)
			require.Error(t, err, out)
			require.Contains(t, out, "system configuration sets core.hooksPath")
			for name, broken := range map[string]struct{ stub, want string }{
				"passes everything":  {"#!/bin/sh\ncat >/dev/null\n", "the " + hook + " hook let a commit through"},
				"refuses every task": {"#!/bin/sh\nenv | grep -q ^QUICBAAS_HOOK_ || exit 0\necho '" + hook + ": refused: x' >&2\nexit 2\n", "the " + hook + " hook refused a commit without the fault"},
				"cannot run":         {"#!/no-such-interpreter\n", "a commit with no hook settings was refused"},
			} {
				t.Run(name, func(t *testing.T) {
					out, err := runHookProbe(t, script, "", map[string]string{hook + ".sh": broken.stub})
					require.Error(t, err, out)
					require.Contains(t, out, broken.want)
				})
			}
		})
	}
}

// TestHooksReadOnlyProbe_FailsWhenTheUIDOwnsTheHooks: the test's uid owns the
// scripts it installs, which is the fault the probe looks for. That it passes
// on root-owned files is the image gate's to show.
func TestHooksReadOnlyProbe_FailsWhenTheUIDOwnsTheHooks(t *testing.T) {
	out, err := runHookProbe(t, hooksReadOnlyProbe, "", nil)
	require.Error(t, err, out)
	require.Contains(t, out, "can write ")
	require.True(t, strings.Contains(out, "hooks/pre-commit"), out)
}
