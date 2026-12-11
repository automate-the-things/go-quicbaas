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
	"encoding/json"
	"strings"
	"testing"
)

// frontendPackageJSON is the web UI's npm manifest, relative to this package.
const frontendPackageJSON = "../../cmd/quicbaas/frontend/package.json"

// makePrerequisites returns the prerequisites of target in makefile: the
// words after `target:` on its rule line, up to a `##` help comment.
func makePrerequisites(makefile, target string) []string {
	start := strings.Index(makefile, "\n"+target+":")
	if start < 0 {
		return nil
	}
	line := makefile[start+len(target)+2:]
	if end := strings.Index(line, "\n"); end >= 0 {
		line = line[:end]
	}
	if help := strings.Index(line, "##"); help >= 0 {
		line = line[:help]
	}
	return strings.Fields(line)
}

// TestFrontendTestsTypeCheckTheSvelteSources pins #1787: CI's frontend gate
// (`make test-frontend`, run by ci.yml's "make test-sdk-ts test-frontend
// test-sdk-js" step) type-checks the Svelte sources with svelte-check before
// the unit tests, so a type error in a .svelte file fails the PR.
func TestFrontendTestsTypeCheckTheSvelteSources(t *testing.T) {
	makefile := readFile(t, makefilePath)

	prereqs := makePrerequisites(makefile, "test-frontend")
	if prereqs == nil {
		t.Fatal("Makefile has no test-frontend rule")
	}
	found := false
	for _, p := range prereqs {
		if p == "check-frontend" {
			found = true
		}
	}
	if !found {
		t.Errorf("test-frontend's prerequisites %q do not include check-frontend: CI's frontend gate does not run svelte-check", prereqs)
	}

	recipe := makeRecipe(makefile, "check-frontend")
	if recipe == "" {
		t.Fatal("Makefile has no check-frontend recipe")
	}
	if !strings.Contains(recipe, "cd cmd/quicbaas/frontend") || !strings.Contains(recipe, "npm run check") {
		t.Errorf("check-frontend does not run the frontend's npm check script:\n%s", recipe)
	}
	if !strings.Contains(makefile, "\n.PHONY: check-frontend\n") {
		t.Error("check-frontend is not declared .PHONY")
	}

	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal([]byte(readFile(t, frontendPackageJSON)), &pkg); err != nil {
		t.Fatalf("parse %s: %v", frontendPackageJSON, err)
	}
	if check := pkg.Scripts["check"]; !strings.HasPrefix(check, "svelte-check ") {
		t.Errorf("the frontend's npm check script is %q, not svelte-check", check)
	}
}

func TestMakePrerequisitesReadsTheRuleLine(t *testing.T) {
	mk := "x\ntest-frontend: install-frontend check-frontend ## Run tests\n\t@true\n"
	got := strings.Join(makePrerequisites(mk, "test-frontend"), ",")
	if got != "install-frontend,check-frontend" {
		t.Errorf("makePrerequisites = %q", got)
	}
	if makePrerequisites(mk, "absent") != nil {
		t.Error("makePrerequisites of an absent target is not nil")
	}
}
