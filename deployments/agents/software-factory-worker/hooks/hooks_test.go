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

// Package hooks tests the worker image's profile hooks: each script runs as
// git runs it, from the core.hooksPath the runner puts in the environment, in a
// temporary repository.
package hooks

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	softwarefactoryworker "github.com/jeremyhahn/go-quicbaas/deployments/agents/software-factory-worker"
)

// guardLine is the one line of credentials.sh the tests change: the image's
// guard directory does not exist on the machine that runs them.
const guardLine = "guard=/etc/quicbaas/gitleaks\n"

// planted is what the stand-in scanner reports. It looks like no credential.
const planted = "planted-marker"

// standInGitleaks reads the commit range it is given from the repository in
// its environment, as gitleaks does, and reports the planted marker. The real
// scanner is proven by the image's own probe.
const standInGitleaks = `#!/bin/bash
set -eu
for argument in "$@"; do
    case "$argument" in
    --log-opts=*) options=${argument#--log-opts=} ;;
    esac
    source=$argument
done
while [ "$#" -gt 0 ]; do
    case "$1" in
    --config) config=$2 ;;
    --gitleaks-ignore-path) ignore=$2 ;;
    --report-path) report=$2 ;;
    --redact) redact=1 ;;
    esac
    shift
done
[ "$config" = "$source/gitleaks.toml" ] && [ "$ignore" = "$source/.gitleaksignore" ] && [ "${redact:-}" = 1 ] || exit 3
[ ! -e "$source/broken" ] || exit 1
patch=$(git -C "$source" log -p -U0 $options)
case "$patch" in
*` + planted + `*)
    printf '[{"File":"src/a.txt","StartLine":2,"RuleID":"planted"}]' >"${report:?}"
    exit 1
    ;;
esac
`

// limitLine is the line of format-lint.sh a test of the limit makes shorter.
const limitLine = "limit=600\n"

// repository is a checkout whose git reads the hooks its environment names.
type repository struct {
	t       *testing.T
	dir     string
	hooks   string
	guard   string
	env     []string
	setting []string
}

func newRepository(t *testing.T, settings ...string) *repository {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	r := &repository{
		t:       t,
		dir:     filepath.Join(root, "work", "checkout"),
		hooks:   filepath.Join(root, "hooks"),
		guard:   filepath.Join(root, "guard"),
		setting: settings,
	}
	bin := filepath.Join(root, "bin")
	for _, dir := range []string{r.dir, r.hooks, r.guard, bin, filepath.Join(root, "home"), filepath.Join(root, "tmp")} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	for _, name := range []string{"common.sh", "protected-paths.sh", "credentials.sh", "format-lint.sh", "tests-locked.sh", "pre-commit"} {
		script, readErr := os.ReadFile(name)
		require.NoError(t, readErr)
		if name == "credentials.sh" {
			require.Equal(t, 1, bytes.Count(script, []byte(guardLine)))
			script = bytes.Replace(script, []byte(guardLine), []byte("guard="+r.guard+"\n"), 1)
		}
		require.NoError(t, os.WriteFile(filepath.Join(r.hooks, name), script, 0o755))
	}
	for _, name := range softwarefactoryworker.RepositoryHooks {
		require.NoError(t, os.Symlink("pre-commit", filepath.Join(r.hooks, name)))
	}
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gitleaks"), []byte(standInGitleaks), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(r.guard, "gitleaks.toml"), nil, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(r.guard, ".gitleaksignore"), nil, 0o644))
	r.env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + filepath.Join(root, "home"),
		"TMPDIR=" + filepath.Join(root, "tmp"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=worker", "GIT_AUTHOR_EMAIL=worker@example.com",
		"GIT_COMMITTER_NAME=worker", "GIT_COMMITTER_EMAIL=worker@example.com",
	}

	r.git("init", "-q", "-b", "main")
	r.write("src/a.txt", "one\n")
	r.write("locked/a.txt", "one\n")
	r.write("exact.txt", "one\n")
	r.write("tests/a_test.txt", "one\n")
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "base")
	r.git("update-ref", "refs/remotes/origin/main", "HEAD")
	r.env = append(r.env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0="+r.hooks)
	return r
}

// own writes one of the repository's own hooks.
func (r *repository) own(dir, name string, mode os.FileMode, body string) {
	r.t.Helper()
	file := filepath.Join(r.dir, dir, name)
	require.NoError(r.t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(r.t, os.WriteFile(file, []byte("#!/bin/sh\n"+body), mode))
}

// beside names what the folder of the checkout holds.
func (r *repository) beside() []string {
	r.t.Helper()
	entries, err := os.ReadDir(filepath.Dir(r.dir))
	require.NoError(r.t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (r *repository) write(path, content string) {
	r.t.Helper()
	file := filepath.Join(r.dir, path)
	require.NoError(r.t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(r.t, os.WriteFile(file, []byte(content), 0o644))
}

// command runs one command in the checkout, with the settings only when asked.
func (r *repository) command(settings []string, stdin, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = r.dir
	cmd.Env = append(append([]string{}, r.env...), settings...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *repository) git(args ...string) string {
	r.t.Helper()
	out, err := r.command(nil, "", "git", args...)
	require.NoError(r.t, err, out)
	return out
}

// commit stages everything and commits as the worker does. It proves that a
// refused commit is not made, and that the hooks leave the index, the checkout
// and the folders beside it as they were.
func (r *repository) commit() (string, error) {
	r.t.Helper()
	r.git("add", "-A")
	return r.commitStaged()
}

func (r *repository) commitStaged() (string, error) {
	r.t.Helper()
	head, status, beside := r.git("rev-parse", "HEAD"), r.git("status", "--porcelain", "-z"), r.beside()
	out, err := r.command(r.setting, "", "git", "commit", "-q", "-m", "change")
	if err != nil {
		assert.Equal(r.t, head, r.git("rev-parse", "HEAD"), "a refused commit moved HEAD")
		assert.Equal(r.t, status, r.git("status", "--porcelain", "-z"), "a hook changed the index or the checkout")
	} else {
		assert.NotEqual(r.t, head, r.git("rev-parse", "HEAD"))
	}
	assert.Equal(r.t, beside, r.beside(), "a hook left something beside the checkout")
	left, readErr := os.ReadDir(filepath.Join(filepath.Dir(r.hooks), "tmp"))
	require.NoError(r.t, readErr)
	assert.Empty(r.t, left, "a hook left a scratch directory")
	assert.Equal(r.t, 1, strings.Count(r.git("worktree", "list", "--porcelain"), "worktree "))
	return out, err
}

func (r *repository) requireRefused(rule, names string) {
	r.t.Helper()
	out, err := r.commit()
	require.Error(r.t, err, out)
	assert.Contains(r.t, out, rule+": refused: ")
	assert.Contains(r.t, out, names)
}

func (r *repository) requireCommitted() {
	r.t.Helper()
	out, err := r.commit()
	require.NoError(r.t, err, out)
	assert.Empty(r.t, out)
}

// edit sends a hook the tool call Claude Code sends before it writes a file.
func (r *repository) edit(script, field, file string) (string, error) {
	r.t.Helper()
	call, err := json.Marshal(map[string]any{
		"tool_name": "Edit", "cwd": r.dir, "tool_input": map[string]string{field: file},
	})
	require.NoError(r.t, err)
	return r.command(r.setting, string(call), filepath.Join(r.hooks, script), "--edit")
}

func requireStatus(t *testing.T, want int, err error, out string) {
	t.Helper()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, out)
	assert.Equal(t, want, exit.ExitCode(), out)
}

func list(t *testing.T, name string, entries ...string) string {
	t.Helper()
	value, err := json.Marshal(entries)
	require.NoError(t, err)
	return name + "=" + string(value)
}

func protect(t *testing.T, entries ...string) string {
	t.Helper()
	return list(t, "QUICBAAS_HOOK_PROTECTED_PATHS", entries...)
}

func bugFix(t *testing.T) []string {
	t.Helper()
	return []string{"QUICBAAS_HOOK_BUG_FIX=1", "QUICBAAS_HOOK_BASE_BRANCH=main", list(t, "QUICBAAS_HOOK_TEST_PATHS", "tests/")}
}

func TestHookProtectedPaths_Refuses(t *testing.T) {
	odd := "locked/a \"b\"\n'c'.txt"
	for name, tc := range map[string]struct {
		change func(r *repository)
		names  string
	}{
		"a change":              {func(r *repository) { r.write("locked/a.txt", "two\n") }, "locked/a.txt"},
		"an add":                {func(r *repository) { r.write("locked/new.txt", "two\n") }, "locked/new.txt"},
		"a delete":              {func(r *repository) { r.git("rm", "-q", "locked/a.txt") }, "locked/a.txt"},
		"a rename out":          {func(r *repository) { r.git("mv", "locked/a.txt", "src/b.txt") }, "locked/a.txt"},
		"a rename in":           {func(r *repository) { r.git("mv", "src/a.txt", "locked/b.txt") }, "locked/b.txt"},
		"an exact path":         {func(r *repository) { r.write("exact.txt", "two\n") }, "exact.txt"},
		"a path of odd letters": {func(r *repository) { r.write(odd, "two\n") }, "locked/a"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepository(t, protect(t, "locked/", "exact.txt", " "))
			tc.change(r)
			r.requireRefused("protected-paths", tc.names)
		})
	}
}

func TestHookProtectedPaths_PassesWhatNoEntryCovers(t *testing.T) {
	r := newRepository(t, protect(t, "locked/", "exact.txt", "src", "", " "))
	r.write("src/a.txt", "two\n")
	r.write("lockedx/a.txt", "two\n")
	r.write("exact.txt.d/a.txt", "two\n")
	r.requireCommitted()
}

func TestHookProtectedPaths_DoesNothingWithoutItsSetting(t *testing.T) {
	for _, settings := range [][]string{nil, {"QUICBAAS_HOOK_PROTECTED_PATHS="}} {
		r := newRepository(t, settings...)
		r.write("locked/a.txt", "two\n")
		r.requireCommitted()
	}
}

func TestHookProtectedPaths_RefusesOnItsOwnError(t *testing.T) {
	for _, value := range []string{"locked/", `{"a":"locked/"}`, `[1]`, `["a"] ["b"]`} {
		r := newRepository(t, "QUICBAAS_HOOK_PROTECTED_PATHS="+value)
		r.write("src/a.txt", "two\n")
		r.requireRefused("protected-paths", "is not a JSON list of strings")
	}
}

func TestHookProtectedPaths_JudgesAnEdit(t *testing.T) {
	r := newRepository(t, protect(t, "locked/"))
	require.NoError(t, os.Symlink("../locked/a.txt", filepath.Join(r.dir, "src", "link")))
	for _, file := range []string{
		filepath.Join(r.dir, "locked/a.txt"), "locked/new/b.txt", "src/../locked/a.txt", "src/link",
	} {
		for _, field := range []string{"file_path", "notebook_path"} {
			out, err := r.edit("protected-paths.sh", field, file)
			requireStatus(t, 2, err, out)
			assert.Contains(t, out, "protected-paths: refused: ")
		}
	}
	for _, file := range []string{"src/a.txt", filepath.Join(filepath.Dir(r.hooks), "home", "locked", "a.txt")} {
		out, err := r.edit("protected-paths.sh", "file_path", file)
		require.NoError(t, err, out)
		assert.Empty(t, out)
	}
	out, err := r.edit("protected-paths.sh", "other", "src/a.txt")
	requireStatus(t, 2, err, out)

	r.setting = nil
	out, err = r.edit("protected-paths.sh", "file_path", "locked/a.txt")
	require.NoError(t, err, out)
	assert.Empty(t, out)
}

func TestHookCredentials(t *testing.T) {
	t.Run("refuses a planted credential", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		r.write("src/a.txt", "one\n"+planted+"\n")
		r.requireRefused("credentials", "src/a.txt carries a credential (line 2: gitleaks rule planted)")
	})
	t.Run("reads the staged content, whatever the attributes say", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		r.write(".gitattributes", "* -diff\n")
		r.write("src/a.txt", planted+"\n")
		r.git("add", "-A")
		r.write("src/a.txt", "one\n")
		out, err := r.commitStaged()
		require.Error(t, err, out)
		assert.Contains(t, out, "credentials: refused: ")
	})
	t.Run("passes a clean change", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		r.write("src/a.txt", "two\n")
		r.requireCommitted()
	})
	t.Run("does nothing without its setting", func(t *testing.T) {
		r := newRepository(t)
		r.write("src/a.txt", planted+"\n")
		r.requireCommitted()
	})
	t.Run("refuses when the scanner fails", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		require.NoError(t, os.WriteFile(filepath.Join(r.guard, "broken"), nil, 0o644))
		r.write("src/a.txt", "two\n")
		r.requireRefused("credentials", "gitleaks failed with status 1")
	})
	t.Run("refuses without the guard's config", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		require.NoError(t, os.Remove(filepath.Join(r.guard, "gitleaks.toml")))
		r.write("src/a.txt", "two\n")
		r.requireRefused("credentials", "does not hold the scanner's config")
	})
}

func TestHookFormatLint(t *testing.T) {
	// The formatter takes trailing blanks off; the linter refuses a word.
	format := `sed -i 's/ *$//' src/*.txt`
	lint := `! grep -rq forbidden src`
	settings := []string{list(t, "QUICBAAS_HOOK_FORMAT", format), list(t, "QUICBAAS_HOOK_LINT", lint)}

	t.Run("refuses an unformatted change", func(t *testing.T) {
		r := newRepository(t, settings...)
		r.write("src/a b.txt", "two  \n")
		r.requireRefused("format-lint", `src/a\ b.txt is not formatted`)
	})
	t.Run("refuses what the lint command fails on", func(t *testing.T) {
		r := newRepository(t, settings...)
		r.write("src/a.txt", "forbidden\n")
		r.requireRefused("format-lint", "the lint command")
	})
	t.Run("refuses when the format command fails", func(t *testing.T) {
		r := newRepository(t, list(t, "QUICBAAS_HOOK_FORMAT", "exit 7"))
		r.write("src/a.txt", "two\n")
		r.requireRefused("format-lint", "failed with status 7")
	})
	t.Run("judges the staged content and not the checkout", func(t *testing.T) {
		r := newRepository(t, settings...)
		r.write("src/a.txt", "two  \n")
		r.git("add", "-A")
		r.write("src/a.txt", "two\n")
		out, err := r.commitStaged()
		require.Error(t, err, out)
		assert.Contains(t, out, "src/a.txt is not formatted")
	})
	t.Run("keeps the container's git configuration for the commands", func(t *testing.T) {
		r := newRepository(t, list(t, "QUICBAAS_HOOK_LINT", `[ "$(git config probe.value)" = kept ] && [ -z "${GIT_INDEX_FILE:-}" ]`),
			"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_1=probe.value", "GIT_CONFIG_VALUE_1=kept")
		r.write("src/a.txt", "two\n")
		r.requireCommitted()
	})
	t.Run("runs in the scratch directory, whatever folder the checkout is in", func(t *testing.T) {
		r := newRepository(t, list(t, "QUICBAAS_HOOK_LINT", `pwd >"$HOME/where"`))
		parent := filepath.Dir(r.dir)
		require.NoError(t, os.Chmod(parent, 0o555))
		t.Cleanup(func() { assert.NoError(t, os.Chmod(parent, 0o755)) })
		r.write("src/a.txt", "two\n")
		r.requireCommitted()
		root := filepath.Dir(r.hooks)
		where, err := os.ReadFile(filepath.Join(root, "home", "where"))
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(string(where), filepath.Join(root, "tmp")+"/"), string(where))
	})
	t.Run("leaves nothing beside the checkout when it is killed", func(t *testing.T) {
		// The command's parent is timeout, whose parent is the hook.
		r := newRepository(t, list(t, "QUICBAAS_HOOK_LINT",
			`read -r pid name state hook rest <"/proc/$PPID/stat" && kill -9 "$hook"`))
		r.write("src/a.txt", "two\n")
		r.git("add", "-A")
		out, err := r.command(r.setting, "", "git", "commit", "-q", "-m", "change")
		require.Error(t, err, out)
		assert.NotContains(t, out, "format-lint: refused: ", "the hook was not killed")
		assert.Equal(t, []string{"checkout"}, r.beside())
	})
	t.Run("the commands reach what is beside the checkout", func(t *testing.T) {
		r := newRepository(t, list(t, "QUICBAAS_HOOK_LINT", `grep -q rule ../handbook/style.txt`))
		r.write("../handbook/style.txt", "rule\n")
		r.write("src/a.txt", "two\n")
		r.requireCommitted()
		r.write("../handbook/style.txt", "none\n")
		r.write("src/a.txt", "three\n")
		r.requireRefused("format-lint", "failed with status 1")
	})
	t.Run("refuses a command that does not end", func(t *testing.T) {
		for _, name := range []string{"QUICBAAS_HOOK_FORMAT", "QUICBAAS_HOOK_LINT"} {
			r := newRepository(t, list(t, name, "sleep 60"))
			file := filepath.Join(r.hooks, "format-lint.sh")
			script, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, 1, bytes.Count(script, []byte(limitLine)))
			require.NoError(t, os.WriteFile(file, bytes.Replace(script, []byte(limitLine), []byte("limit=1\n"), 1), 0o755))
			r.write("src/a.txt", "two\n")
			r.requireRefused("format-lint", "did not finish within 1 seconds")
		}
	})
	t.Run("a command's own status 124 is a failure and not a limit", func(t *testing.T) {
		r := newRepository(t, list(t, "QUICBAAS_HOOK_LINT", "exit 124"))
		r.write("src/a.txt", "two\n")
		r.requireRefused("format-lint", "failed with status 124")
	})
	t.Run("passes a clean change", func(t *testing.T) {
		r := newRepository(t, settings...)
		r.write("src/a.txt", "two\n")
		r.requireCommitted()
	})
	t.Run("does nothing without its setting", func(t *testing.T) {
		r := newRepository(t)
		r.write("src/a.txt", "forbidden  \n")
		r.requireCommitted()
	})
}

func TestHookTestsLocked(t *testing.T) {
	for name, change := range map[string]func(r *repository){
		"a change": func(r *repository) { r.write("tests/a_test.txt", "two\n") },
		"a delete": func(r *repository) { r.git("rm", "-q", "tests/a_test.txt") },
		"a rename": func(r *repository) { r.git("mv", "tests/a_test.txt", "tests/b_test.txt") },
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			r := newRepository(t, bugFix(t)...)
			change(r)
			r.requireRefused("tests-locked", "tests/a_test.txt is a test the base branch holds")
		})
	}
	t.Run("passes a new test and a changed source", func(t *testing.T) {
		r := newRepository(t, bugFix(t)...)
		r.write("tests/new_test.txt", "two\n")
		r.write("src/a.txt", "two\n")
		r.requireCommitted()
		r.write("tests/new_test.txt", "three\n")
		r.requireCommitted()
	})
	t.Run("passes a test put back to the base's content", func(t *testing.T) {
		r := newRepository(t)
		r.write("tests/a_test.txt", "two\n")
		r.requireCommitted()
		r.setting = bugFix(t)
		r.write("tests/a_test.txt", "one\n")
		r.requireCommitted()
	})
	t.Run("does nothing without the flag", func(t *testing.T) {
		r := newRepository(t, bugFix(t)[1:]...)
		r.write("tests/a_test.txt", "two\n")
		r.requireCommitted()
	})
	t.Run("does nothing without test paths", func(t *testing.T) {
		r := newRepository(t, bugFix(t)[:2]...)
		r.write("tests/a_test.txt", "two\n")
		r.requireCommitted()
	})
	t.Run("refuses when the base is not there", func(t *testing.T) {
		r := newRepository(t, bugFix(t)...)
		r.git("update-ref", "-d", "refs/remotes/origin/main")
		r.write("src/a.txt", "two\n")
		r.requireRefused("tests-locked", "refs/remotes/origin/main is not in this repository")
	})
	t.Run("refuses without a base branch", func(t *testing.T) {
		r := newRepository(t, bugFix(t)[0], bugFix(t)[2])
		r.write("src/a.txt", "two\n")
		r.requireRefused("tests-locked", "QUICBAAS_HOOK_BASE_BRANCH names no branch")
	})
	t.Run("judges an edit", func(t *testing.T) {
		r := newRepository(t, bugFix(t)...)
		out, err := r.edit("tests-locked.sh", "file_path", "tests/a_test.txt")
		requireStatus(t, 2, err, out)
		assert.Contains(t, out, "tests-locked: refused: ")
		for _, file := range []string{"tests/new_test.txt", "src/a.txt"} {
			out, err = r.edit("tests-locked.sh", "file_path", file)
			require.NoError(t, err, out)
			assert.Empty(t, out)
		}
	})
}

func TestHookPreCommit_RunsTheRepositorysOwnHookLast(t *testing.T) {
	own := func(r *repository, mode os.FileMode, body string) { r.own(".git/hooks", "pre-commit", mode, body) }
	t.Run("its status is the answer and it gets the arguments", func(t *testing.T) {
		r := newRepository(t)
		own(r, 0o755, "echo \"own hook: $*\"\nexit 5\n")
		out, err := r.command(nil, "", filepath.Join(r.hooks, "pre-commit"), "one", "two")
		requireStatus(t, 5, err, out)
		assert.Equal(t, "own hook: one two\n", out)
		r.write("src/a.txt", "two\n")
		out, err = r.commit()
		require.Error(t, err, out)
	})
	t.Run("one that is not executable is not run", func(t *testing.T) {
		r := newRepository(t)
		own(r, 0o644, "exit 5\n")
		r.write("src/a.txt", "two\n")
		r.requireCommitted()
	})
	t.Run("it does not run after a refusal, and every refusal is named", func(t *testing.T) {
		r := newRepository(t, append(bugFix(t), protect(t, "locked/"))...)
		own(r, 0o755, "echo own hook\n")
		r.write("locked/a.txt", "two\n")
		r.write("tests/a_test.txt", planted+"\n")
		out, err := r.commit()
		require.Error(t, err, out)
		assert.NotContains(t, out, "own hook")
		for _, rule := range []string{"protected-paths", "credentials", "tests-locked"} {
			assert.Contains(t, out, rule+": refused: ")
		}
	})
}

// TestHooks_TheRepositorysOtherHooksStillRun: core.hooksPath hides every hook of
// the repository, so each name it could hold hands on to the repository's own.
func TestHooks_TheRepositorysOtherHooksStillRun(t *testing.T) {
	t.Run("commit-msg judges the message", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		r.own(".git/hooks", "commit-msg", 0o755, `grep -q ticket "$1" || { echo "no ticket"; exit 1; }`+"\n")
		r.write("src/a.txt", "two\n")
		out, err := r.commit()
		require.Error(t, err, out)
		assert.Contains(t, out, "no ticket")
		out, err = r.command(r.setting, "", "git", "commit", "-q", "-m", "a ticket")
		require.NoError(t, err, out)
	})
	t.Run("pre-push gets its arguments and its input", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		root := filepath.Dir(r.hooks)
		remote := filepath.Join(root, "remote.git")
		r.git("init", "-q", "--bare", remote)
		r.git("remote", "add", "origin", remote)
		r.own(".git/hooks", "pre-push", 0o755, `{ echo "$*"; cat; } >"$HOME/pushed"`+"\n")
		r.git("push", "-q", "origin", "main")
		pushed, err := os.ReadFile(filepath.Join(root, "home", "pushed"))
		require.NoError(t, err)
		assert.Contains(t, string(pushed), "origin "+remote+"\n")
		assert.Contains(t, string(pushed), "refs/heads/main "+strings.TrimSpace(r.git("rev-parse", "HEAD"))+" refs/heads/main ")

		r.own(".git/hooks", "pre-push", 0o755, "exit 1\n")
		out, err := r.command(r.setting, "", "git", "push", "origin", "main:other")
		require.Error(t, err, out)
	})
	t.Run("a hooks directory the repository configures", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		r.git("config", "core.hooksPath", ".husky")
		r.own(".husky", "pre-commit", 0o755, "echo husky pre-commit\n")
		r.own(".husky", "commit-msg", 0o755, "echo husky commit-msg\n")
		r.write("src/a.txt", "two\n")
		out, err := r.commit()
		require.NoError(t, err, out)
		assert.Equal(t, "husky pre-commit\nhusky commit-msg\n", out)
		r.write("locked/a.txt", "two\n")
		out, err = r.commit()
		require.Error(t, err, out)
		assert.Contains(t, out, "protected-paths: refused: ")
		assert.NotContains(t, out, "husky")
	})
	t.Run("reference-transaction, from the first reference of a repository", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		root := filepath.Dir(r.hooks)
		template := filepath.Join(root, "template")
		seen := filepath.Join(root, "home", "seen")
		body := `echo "$1" >>"$HOME/seen"; cat >/dev/null` + "\n"
		require.NoError(t, os.MkdirAll(filepath.Join(template, "hooks"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(template, "hooks", "reference-transaction"), []byte("#!/bin/sh\n"+body), 0o755))
		r.git("init", "-q", "--template="+template, filepath.Join(root, "new"))
		assert.FileExists(t, seen)
		r.git("init", "-q", "--template=", filepath.Join(root, "plain"))

		require.NoError(t, os.Remove(seen))
		r.own(".git/hooks", "reference-transaction", 0o755, body)
		r.git("worktree", "add", "-q", "--detach", filepath.Join(root, "linked"))
		assert.FileExists(t, seen)
		require.NoError(t, os.Remove(seen))
		r.git("tag", "one")
		assert.FileExists(t, seen)
	})
	t.Run("a repository that receives a push", func(t *testing.T) {
		r := newRepository(t, protect(t, "locked/"))
		root := filepath.Dir(r.hooks)
		remote := filepath.Join(root, "remote.git")
		r.git("clone", "-q", "--bare", r.dir, remote)
		r.git("clone", "-q", remote, filepath.Join(root, "clone"))
		r.git("push", "-q", remote, "main:one")
		receive := filepath.Join(remote, "hooks", "pre-receive")
		require.NoError(t, os.MkdirAll(filepath.Dir(receive), 0o755))
		require.NoError(t, os.WriteFile(receive, []byte("#!/bin/sh\necho own pre-receive\nexit 1\n"), 0o755))
		out, err := r.command(r.setting, "", "git", "push", remote, "main:two")
		require.Error(t, err, out)
		assert.Contains(t, out, "own pre-receive")
	})
}

// TestHooks_JudgeWhatGitCommitMakes: git runs pre-commit for git commit alone.
// A commit another command makes is left to the daemon's guard; a merge that
// stopped on a conflict is ended by git commit, against the branch it is on.
func TestHooks_JudgeWhatGitCommitMakes(t *testing.T) {
	r := newRepository(t, protect(t, "locked/"))
	branch := func(name, source string) {
		r.git("switch", "-q", "-c", name, "refs/remotes/origin/main")
		r.write("locked/a.txt", name+"\n")
		r.write(source, name+"\n")
		r.git("add", "-A")
		r.git("commit", "-q", "-m", name)
		r.git("switch", "-q", "main")
	}
	branch("picked", "src/picked.txt")
	branch("clean", "src/clean.txt")
	branch("conflict", "src/a.txt")

	for _, args := range [][]string{{"cherry-pick", "picked"}, {"reset", "-q", "--hard", "HEAD^"}, {"merge", "--no-ff", "--no-edit", "clean"}} {
		out, err := r.command(r.setting, "", "git", args...)
		require.NoError(t, err, out)
	}
	r.git("reset", "-q", "--hard", "refs/remotes/origin/main")
	r.write("src/a.txt", "main\n")
	r.requireCommitted()
	out, err := r.command(r.setting, "", "git", "merge", "--no-edit", "conflict")
	require.Error(t, err, out)
	r.write("src/a.txt", "both\n")
	r.requireRefused("protected-paths", "locked/a.txt")
}

// TestHookManagedSettings_HoldsHooksOnly: the file is root-owned policy for
// every Claude Code session of the image, so it sets nothing but the hooks.
func TestHookManagedSettings_HoldsHooksOnly(t *testing.T) {
	content, err := os.ReadFile("claude-managed-settings.json")
	require.NoError(t, err)
	var settings map[string]map[string][]struct {
		Matcher string
		Hooks   []struct{ Type, Command string }
	}
	require.NoError(t, json.Unmarshal(content, &settings))
	require.Len(t, settings, 1)
	require.Len(t, settings["hooks"], 1)
	before := settings["hooks"]["PreToolUse"]
	require.Len(t, before, 1)
	assert.Equal(t, "Edit|MultiEdit|Write|NotebookEdit", before[0].Matcher)
	var commands []string
	for _, hook := range before[0].Hooks {
		assert.Equal(t, "command", hook.Type)
		commands = append(commands, hook.Command)
	}
	assert.Equal(t, []string{
		"/etc/quicbaas/hooks/protected-paths.sh --edit",
		"/etc/quicbaas/hooks/tests-locked.sh --edit",
	}, commands)
}
