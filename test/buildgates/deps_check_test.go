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

package buildgates

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// recipeGapRe matches a line make allows inside a recipe that is no recipe
// line: a blank line, a comment or a conditional directive.
var recipeGapRe = regexp.MustCompile(`^\s*($|#|(ifeq|ifneq|ifdef|ifndef|else|endif)\b)`)

// makeRecipe returns the recipe lines of target in makefile, the tab-indented
// lines under `target:`, joined with newlines. Some gates look for a line that
// must be there and some for one that must not, so a recipe that could be read
// as shorter or longer is an error: one that goes on after a blank line, a
// comment or a conditional, one whose continued line runs into a line without
// a tab, and one that starts on the target's own line. A target that is
// missing or has no recipe is an error too.
func makeRecipe(makefile, target string) (string, error) {
	_, rest, found := strings.Cut("\n"+makefile, "\n"+target+":")
	if !found {
		return "", fmt.Errorf("the Makefile has no %s target", target)
	}
	lines := strings.Split(rest, "\n")
	if header, _, _ := strings.Cut(lines[0], "#"); strings.Contains(header, ";") {
		return "", fmt.Errorf("the %s recipe starts on the target's own line", target)
	}
	var recipe []string
	gap := false
	for _, line := range lines[1:] {
		if strings.HasPrefix(line, "\t") {
			if gap {
				return "", fmt.Errorf("the %s recipe is not one block of lines: %q follows a blank line, a comment or a conditional", target, line)
			}
			recipe = append(recipe, line)
			continue
		}
		if n := len(recipe); n > 0 && !gap && strings.HasSuffix(recipe[n-1], `\`) {
			return "", fmt.Errorf("the %s recipe continues %q on a line without a tab", target, recipe[n-1])
		}
		if !recipeGapRe.MatchString(line) {
			break
		}
		gap = true
	}
	if len(recipe) == 0 {
		return "", fmt.Errorf("the %s target has no recipe", target)
	}
	return strings.Join(recipe, "\n"), nil
}

// makefileRecipe returns the recipe of target in the repository's Makefile.
func makefileRecipe(t *testing.T, target string) string {
	t.Helper()
	recipe, err := makeRecipe(readFile(t, makefilePath), target)
	if err != nil {
		t.Fatal(err)
	}
	return recipe
}

func TestMakeRecipeReadsOneBlock(t *testing.T) {
	tests := []struct {
		name     string
		makefile string
		want     string
		wantErr  string
	}{
		{name: "recipe ends at the next target", makefile: "x: dep ## help\n\ta\n\tb\ny:\n\tc\n", want: "\ta\n\tb"},
		{name: "blank line ends the recipe", makefile: "x:\n\ta\n\n.PHONY: y\ny:\n\tc\n", want: "\ta"},
		{name: "comment of the next target", makefile: "x:\n\ta\n\n# y runs c.\ny:\n\tc\n", want: "\ta"},
		{name: "continued line", makefile: "x:\n\ta; \\\n\tb\n", want: "\ta; \\\n\tb"},
		{name: "a longer name is another target", makefile: "x-y:\n\tc\nx:\n\ta\n", want: "\ta"},
		{name: "end of file", makefile: "x:\n\ta", want: "\ta"},
		{name: "blank line inside the recipe", makefile: "x:\n\ta\n\n\tb\n", wantErr: "not one block"},
		{name: "blank line before the recipe", makefile: "x:\n\n\ta\n", wantErr: "not one block"},
		{name: "comment inside the recipe", makefile: "x:\n\ta\n# note\n\tb\n", wantErr: "not one block"},
		{name: "conditional inside the recipe", makefile: "x:\n\ta\nifdef Y\n\tb\nendif\n", wantErr: "not one block"},
		{name: "continued into a blank line", makefile: "x:\n\ta; \\\n\n\tb\n", wantErr: "without a tab"},
		{name: "continued without a tab", makefile: "x:\n\ta; \\\n  b\n", wantErr: "without a tab"},
		{name: "recipe on the target's line", makefile: "x: dep; a\n\tb\n", wantErr: "own line"},
		{name: "semicolon in the help text", makefile: "x: dep ## one; two\n\ta\n", want: "\ta"},
		{name: "missing target", makefile: "y:\n\tc\n", wantErr: "no x target"},
		{name: "target without a recipe", makefile: "x: dep\ny:\n\tc\n", wantErr: "no recipe"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := makeRecipe(tt.makefile, "x")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("makeRecipe = %q, %v, want an error with %q", got, err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("makeRecipe = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

// sumdbProblem names why a deps-check recipe would run the go command with
// the image's read-only GOPATH, where it keeps the checksum database's state
// ($GOPATH/pkg/sumdb), or with checksum verification turned off. It returns
// "" when the recipe pins GOMODCACHE and then points GOPATH at a temporary
// directory before its first go command that resolves modules.
func sumdbProblem(recipe string) string {
	for _, off := range []string{"GOSUMDB=off", "GONOSUMCHECK", "-insecure"} {
		if strings.Contains(recipe, off) {
			return "it turns checksum verification off with " + off
		}
	}
	firstList := strings.Index(recipe, "$(GOCMD) list")
	if firstList < 0 {
		return "it runs no go list"
	}
	before := recipe[:firstList]
	modcache := strings.Index(before, `export GOMODCACHE="$$($(GOCMD) env GOMODCACHE)"`)
	tmp := strings.Index(before, "mktemp -d")
	gopath := strings.Index(before, "export GOPATH=")
	switch {
	case tmp < 0 || gopath < 0:
		return "it never points GOPATH at a temporary directory before go list"
	case modcache < 0 || modcache > gopath:
		return "it moves GOPATH without pinning GOMODCACHE first"
	}
	return ""
}

func TestDepsCheckGivesTheGoCommandAWritableSumdb(t *testing.T) {
	recipe := makefileRecipe(t, "deps-check")
	if problem := sumdbProblem(recipe); problem != "" {
		t.Errorf("deps-check would fail to record the checksum database's state: %s", problem)
	}
}

func TestSumdbProblemFindsAReadOnlySumdb(t *testing.T) {
	const list = "\t$(GOCMD) list -m -u all; \\\n"
	const pin = "\texport GOMODCACHE=\"$$($(GOCMD) env GOMODCACHE)\"; \\\n"
	const tmp = "\td=\"$$(mktemp -d)\"; \\\n\texport GOPATH=\"$$d\"; \\\n"
	cases := map[string]struct {
		recipe  string
		problem bool
	}{
		"image GOPATH":         {recipe: list, problem: true},
		"GOPATH after go list": {recipe: pin + list + tmp, problem: true},
		"GOPATH without pin":   {recipe: tmp + list, problem: true},
		"pin after GOPATH":     {recipe: tmp + pin + list, problem: true},
		"verification off":     {recipe: "\texport GOSUMDB=off; \\\n" + pin + tmp + list, problem: true},
		"temporary GOPATH":     {recipe: pin + tmp + list},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := sumdbProblem(tc.recipe); (got != "") != tc.problem {
				t.Errorf("sumdbProblem = %q, want a problem: %v", got, tc.problem)
			}
		})
	}
}
