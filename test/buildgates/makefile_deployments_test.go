package buildgates

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	// makefileDeploymentPath matches a path under deployments/ at the start of
	// a word, and the character that ends its literal part when the rest is a
	// variable or a pattern.
	makefileDeploymentPath = regexp.MustCompile(`(?:^|[^\w./)-])(?:\./|\$\(CURDIR\)/)?(deployments/[\w./-]*)([$*?\[{%]?)`)
	// makefileDeploymentVar matches a variable whose value is such a path.
	makefileDeploymentVar = regexp.MustCompile(`(?m)^(\w+)[ \t]*[:?]?=[ \t]*(deployments/[\w./-]*)[ \t]*$`)
)

// missingDeploymentPaths returns each path under deployments/ that makefile
// names outside a comment and root does not hold. Variables set to such a path
// are expanded. Of a path that continues with a variable or a pattern, the
// directory before it must exist.
func missingDeploymentPaths(root, makefile string) []string {
	for _, m := range makefileDeploymentVar.FindAllStringSubmatch(makefile, -1) {
		makefile = strings.ReplaceAll(makefile, "$("+m[1]+")", m[2])
	}
	var missing []string
	for line := range strings.Lines(makefile) {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, m := range makefileDeploymentPath.FindAllStringSubmatch(line, -1) {
			name := strings.TrimRight(m[1], ".")
			if m[2] != "" {
				name = path.Dir(name + "x")
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(name))); err != nil && !slices.Contains(missing, name) {
				missing = append(missing, name)
			}
		}
	}
	return missing
}

// TestMakefileNamesOnlyDeploymentPathsThatExist: a target that applies, builds
// or starts something under deployments/ names what the repository holds.
func TestMakefileNamesOnlyDeploymentPathsThatExist(t *testing.T) {
	makefile := readRepoFile(t, "Makefile")
	if !makefileDeploymentPath.MatchString(makefile) {
		t.Fatal("the Makefile names no path under deployments/, so this test checks nothing")
	}
	for _, name := range missingDeploymentPaths(repoRoot, makefile) {
		t.Errorf("the Makefile names %s, which does not exist", name)
	}
}

func TestMissingDeploymentPaths_NamesEachMissingPath(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "deployments", "app"), 0o750); err != nil {
		t.Fatalf("create the fixture directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "deployments", "app", "compose.yml"), nil, 0o600); err != nil {
		t.Fatalf("write the fixture file: %v", err)
	}
	for name, tc := range map[string]struct {
		makefile string
		want     []string
	}{
		"existing directory":        {"up:\n\tkubectl apply -f deployments/app/\n", nil},
		"existing file":             {"up:\n\t@F=\"deployments/app/compose.yml\"; run $$F\n", nil},
		"missing directory":         {"up:\n\tkubectl apply -f deployments/dev/\n", []string{"deployments/dev/"}},
		"missing from the root":     {"up:\n\trun $(CURDIR)/deployments/dev ./deployments/prod\n", []string{"deployments/dev", "deployments/prod"}},
		"missing prerequisite":      {"up: deployments/app/none.yml\n", []string{"deployments/app/none.yml"}},
		"named twice":               {"up:\n\trun deployments/dev deployments/dev\n", []string{"deployments/dev"}},
		"missing through variable":  {"D := deployments/app\nup:\n\trun $(D)/none.yml\n", []string{"deployments/app/none.yml"}},
		"existing through variable": {"D := deployments/app\nup:\n\trun $(D)/compose.yml\n", nil},
		"pattern in existing":       {"up:\n\trun deployments/app/*.yml deployments/app/c-$(X).yml\n", nil},
		"pattern in missing":        {"up:\n\trun deployments/dev/$(X).yml\n", []string{"deployments/dev"}},
		"comment":                   {"# see deployments/dev\nup:\n\t@# not deployments/app\n", nil},
		"another tree":              {"up:\n\trun other/deployments/dev\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := missingDeploymentPaths(root, tc.makefile); !slices.Equal(got, tc.want) {
				t.Errorf("missing = %q, want %q", got, tc.want)
			}
		})
	}
}
