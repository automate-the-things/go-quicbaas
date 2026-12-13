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
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestMakeCheckFrontendRunsSvelteCheck holds that make check-frontend
// type-checks the frontend: it builds the TypeScript SDK, installs the
// frontend and runs the package's check script, which is svelte-check.
func TestMakeCheckFrontendRunsSvelteCheck(t *testing.T) {
	out := repoMakeDryRun(t, "check-frontend")
	if !strings.Contains(out, "npm run check") {
		t.Errorf("make -n check-frontend does not run the frontend's check script:\n%s", out)
	}
	if !strings.Contains(out, "npm ci") {
		t.Errorf("make -n check-frontend does not install the frontend from its lockfile first:\n%s", out)
	}
	// svelte-check reads @quicbaas/sdk's declarations from sdk/typescript/dist:
	// the SDK is compiled before the check, so it never reads stale ones.
	sdk, check := strings.Index(out, "typescript/bin/tsc"), strings.Index(out, "npm run check")
	if sdk == -1 || check == -1 || sdk > check {
		t.Errorf("make -n check-frontend does not build the TypeScript SDK before svelte-check:\n%s", out)
	}

	var pkg struct {
		Scripts map[string]string `yaml:"scripts"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "cmd", "quicbaas", "frontend", "package.json")), &pkg); err != nil {
		t.Fatalf("parse the frontend's package.json: %v", err)
	}
	if check := pkg.Scripts["check"]; !strings.HasPrefix(check, "svelte-check ") {
		t.Errorf("the frontend's check script is %q; it must run svelte-check", check)
	}
}
