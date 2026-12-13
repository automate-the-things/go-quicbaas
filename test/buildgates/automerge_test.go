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

// TestAutomergeHeaderVersion holds automerge.yml to template v13.8 (v13.7's
// behaviour, a corrected open-PR count), which
// only restarts a held CI run: the merge job, its approver list and its
// schedule are gone.
func TestAutomergeHeaderVersion(t *testing.T) {
	src := readFile(t, filepath.Join(workflowsDir, "automerge.yml"))
	first, _, _ := strings.Cut(src, "\n")
	if !strings.HasPrefix(first, "# automerge v13.8") {
		t.Errorf("automerge.yml line 1 is %q, want it to start with %q", first, "# automerge v13.8")
	}
	for _, gone := range []string{"\n  merge:\n", "vars.AUTOMERGE_APPROVERS", "secrets.AGENT_TOKEN", "\n  schedule:\n"} {
		if strings.Contains(src, gone) {
			t.Errorf("automerge.yml still holds %q; v13.7 removed the merge job and everything only it used", gone)
		}
	}
}
