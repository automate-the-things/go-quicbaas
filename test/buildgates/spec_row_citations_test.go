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

// specFeatureRow returns the docs/SPEC.md feature-table row of feature, or
// "" when the table has no such row.
func specFeatureRow(spec, feature string) string {
	prefix := "| " + feature + " |"
	for _, line := range strings.Split(spec, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

// TestSpecRowsCiteTheirPlanIssues: the secrets and security-hardening rows
// cite the issues of their plans, so slice lanes for those issues name
// their row (#3687).
func TestSpecRowsCiteTheirPlanIssues(t *testing.T) {
	spec := readFile(t, filepath.Join(repoRoot, "docs", "SPEC.md"))
	for feature, issue := range map[string]string{
		"secrets":            "#2751",
		"security-hardening": "#3166",
	} {
		row := specFeatureRow(spec, feature)
		if row == "" {
			t.Errorf("docs/SPEC.md has no %s row", feature)
			continue
		}
		if !strings.Contains(row, issue) {
			t.Errorf("docs/SPEC.md %s row does not cite %s", feature, issue)
		}
	}
}

func TestSpecFeatureRowMatchesOnlyTheNamedFeature(t *testing.T) {
	spec := "| secrets-extra | x (#1) |\n| secrets | y (#2751) |"
	if row := specFeatureRow(spec, "secrets"); !strings.Contains(row, "#2751") {
		t.Fatalf("row = %q, want the secrets row", row)
	}
	if row := specFeatureRow(spec, "missing"); row != "" {
		t.Fatalf("row = %q, want none", row)
	}
}
