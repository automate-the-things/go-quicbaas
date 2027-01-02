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
	"path/filepath"
	"strings"
	"testing"
)

// TestSDKLicence_RunsInLint pins the SDK licence checker into both halves of
// the lint gate: lint-pre, which `make lint` runs, and lint-core, which the CI
// Lint job runs.
func TestSDKLicence_RunsInLint(t *testing.T) {
	for _, target := range []string{"lint", "lint-pre", "lint-core"} {
		t.Run(target, func(t *testing.T) {
			out := makeDryRun(t, filepath.Join(repoRoot, "Makefile"), target, "GO_BUILD_TAGS=")
			if !strings.Contains(out, "run ./scripts/verifysdklicence") {
				t.Errorf("make -n %s does not run verify-sdk-licence (no scripts/verifysdklicence in the recipe)", target)
			}
		})
	}
}
