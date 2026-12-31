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

// gtpSeamNeeds maps each go-trusted-platform need of row gtp-seam-rows
// (#2611) to the go-quicbaas SPEC row that carries it.
var gtpSeamNeeds = []struct{ need, row string }{
	{"ConfigProcessor secret-resolution status", "secrets"},
	{"the DICE root type", "dice-root-class"},
	{"`NewPeerAttestationVerifier`", "peer-attestation-reexport"},
	{"enrollment (`RegisterChallenge`", "acme"},
	{"`BuiltInRoles`", "builtin-roles-reexport"},
	{"`ca:sign-csr`", "ca-sign-csr-permission"},
	{"pi-node-roles on arm64", "arm64-node-roles"},
	{"sev-snp", "measurement-register"},
}

// TestGTPSeamNeedsNameARow: each go-trusted-platform need names a
// go-quicbaas row id, and the named row exists in docs/SPEC.md and links
// back to the go-trusted-platform need and #2611.
func TestGTPSeamNeedsNameARow(t *testing.T) {
	spec := readFile(t, filepath.Join(repoRoot, "docs", "SPEC.md"))
	seam := specFeatureRow(spec, "gtp-seam-rows")
	if seam == "" {
		t.Fatal("docs/SPEC.md has no gtp-seam-rows row")
	}
	for _, n := range gtpSeamNeeds {
		i := strings.Index(seam, n.need)
		if i < 0 {
			t.Errorf("gtp-seam-rows does not state the need %q", n.need)
			continue
		}
		clause, _, _ := strings.Cut(seam[i:], ";")
		if !strings.Contains(clause, "→ `"+n.row+"`") {
			t.Errorf("gtp-seam-rows names no row for %q (want → `%s` in %q)", n.need, n.row, clause)
		}
		row := specFeatureRow(spec, n.row)
		if row == "" {
			t.Errorf("docs/SPEC.md has no %s row (need %q)", n.row, n.need)
			continue
		}
		if !strings.Contains(row, "go-trusted-platform") || !strings.Contains(row, "#2611") {
			t.Errorf("docs/SPEC.md %s row is not linked to go-trusted-platform's need %q (#2611)", n.row, n.need)
		}
	}
}
