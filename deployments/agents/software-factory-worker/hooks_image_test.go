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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hookFiles reads hooks/, the source of what the Dockerfile writes, keyed by
// the path each file has in the image.
func hookFiles(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir("hooks")
	require.NoError(t, err)
	files := map[string]string{}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		content, readErr := os.ReadFile(filepath.Join("hooks", entry.Name()))
		require.NoError(t, readErr)
		path := HooksDir + "/" + entry.Name()
		if entry.Name() == "claude-managed-settings.json" {
			path = ClaudeManagedSettings
		}
		files[path] = string(content)
	}
	return files
}

func TestDockerfile_InstallsTheHooksReadOnly(t *testing.T) {
	dockerfile := string(Dockerfile)
	user := strings.Index(dockerfile, "\nUSER ")
	require.Positive(t, user)
	files := hookFiles(t)
	require.Len(t, files, len(Hooks)+3, "the hooks, what they share, the dispatcher and Claude Code's settings")

	for path, content := range files {
		mode := "0555"
		if path == ClaudeManagedSettings {
			mode = "0644"
		}
		// The body between the instruction and its delimiter, byte for byte.
		_, rest, found := strings.Cut(dockerfile, "' "+path+"\n")
		require.True(t, found, "the Dockerfile does not write %s from a heredoc", path)
		at := len(dockerfile) - len(rest)
		line := dockerfile[strings.LastIndex(dockerfile[:at-1], "\n")+1 : at-1]
		instruction, delimiter, found := strings.Cut(strings.TrimSuffix(line, "' "+path), " <<'")
		require.True(t, found, "%s is not written from a quoted heredoc: %s", path, line)
		assert.Equal(t, "COPY --chown=root:root --chmod="+mode, instruction, path)
		body, _, found := strings.Cut(rest, "\n"+delimiter+"\n")
		require.True(t, found, path)
		assert.Equal(t, content, body+"\n", "%s differs from its source in hooks/", path)
		assert.Less(t, at, user, "%s is written after USER", path)
	}

	for _, line := range []string{
		"chown -R root:root " + HooksDir + " " + filepath.Dir(ClaudeManagedSettings) + ";",
		"chmod 0755 /etc/quicbaas " + HooksDir + " " + filepath.Dir(ClaudeManagedSettings) + ";",
		"if git config --system --get core.hooksPath; then exit 1; fi\n",
	} {
		at := strings.Index(dockerfile, line)
		require.Positive(t, at, line)
		assert.Less(t, at, user, line)
	}
	// Only the runner names the hooks, and only to an ai-native worker: a
	// setting of the image would hide every other project's own hooks.
	assert.NotContains(t, dockerfile, "core.hooksPath "+HooksDir)
	// Each other hook git could look for hands on to the repository's own.
	_, loop, found := strings.Cut(dockerfile, "    for name in applypatch-msg ")
	require.True(t, found)
	names, body, found := strings.Cut("applypatch-msg "+loop, "; do")
	require.True(t, found)
	assert.Equal(t, RepositoryHooks, strings.Fields(strings.ReplaceAll(names, "\\\n", " ")))
	assert.True(t, strings.HasPrefix(body, " \\\n        ln -s pre-commit \""+HooksDir+"/$name\"; \\\n    done; "), "the names are not linked")
	assert.Contains(t, dockerfile, "\n      "+LabelHooks+`="`+strings.Join(Hooks, " ")+`" \`+"\n")
}

func TestHooks_ReadWhatTheImageAndTheRunnerWrite(t *testing.T) {
	files := hookFiles(t)
	for _, name := range Hooks {
		require.Contains(t, files, HooksDir+"/"+name+".sh")
	}
	for name, variables := range map[string][]string{
		"protected-paths": {EnvHookProtectedPaths},
		"credentials":     {EnvHookProtectedPaths},
		"format-lint":     {EnvHookFormat, EnvHookLint},
		"tests-locked":    {EnvHookBugFix, EnvHookTestPaths, EnvHookBaseBranch},
	} {
		for _, variable := range variables {
			assert.Contains(t, files[HooksDir+"/"+name+".sh"], variable, name)
		}
	}
	assert.Contains(t, files[HooksDir+"/tests-locked.sh"], `"$`+EnvHookBugFix+`" = `+HookBugFix+" ]")
	assert.Contains(t, files[HooksDir+"/credentials.sh"], "\nguard="+GitleaksGuardDir+"\n")
	assert.Contains(t, files[ClaudeManagedSettings], HooksDir+"/protected-paths.sh --edit")
	assert.Contains(t, files[ClaudeManagedSettings], HooksDir+"/tests-locked.sh --edit")
}

func TestHooksFromLabels(t *testing.T) {
	assert.Equal(t, Hooks, HooksFromLabels(map[string]string{LabelHooks: strings.Join(Hooks, " ")}))
	assert.Empty(t, HooksFromLabels(nil))
}
