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
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// compositionCleanUpHeading is the docs/SPEC.md section that lists what is
// left of the withdrawn remote-daemon topology (SPEC row composition,
// #1648). The row's acceptance is that its table is empty.
const compositionCleanUpHeading = "### Composition clean-up"

// cleanUpTableRows returns the data rows of the first table under heading in
// the markdown text spec: every table line after the header and its
// separator, up to the next heading. found is false when the heading is
// missing.
func cleanUpTableRows(spec, heading string) (rows []string, found bool) {
	lines := strings.Split(spec, "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == heading {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil, false
	}
	tableLine := 0
	for _, line := range lines[start:] {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			break
		}
		if !strings.HasPrefix(trimmed, "|") {
			if tableLine > 0 {
				break
			}
			continue
		}
		tableLine++
		if tableLine > 2 {
			rows = append(rows, trimmed)
		}
	}
	return rows, true
}

// TestCompositionCleanUpSectionStays: the composition row links to the
// Composition clean-up section, so it stays in docs/SPEC.md with its table
// empty. TestCompositionCleanUpTableIsEmpty holds that table empty.
func TestCompositionCleanUpSectionStays(t *testing.T) {
	spec := readFile(t, filepath.Join(repoRoot, "docs", "SPEC.md"))
	if _, found := cleanUpTableRows(spec, compositionCleanUpHeading); !found {
		t.Fatalf("docs/SPEC.md has no %q section; the composition row links to it", compositionCleanUpHeading)
	}
}

// TestCompositionCleanUpTableIsEmpty: the Composition clean-up table in
// docs/SPEC.md lists no departure. A listed departure means the composition
// row is not done.
func TestCompositionCleanUpTableIsEmpty(t *testing.T) {
	spec := readFile(t, filepath.Join(repoRoot, "docs", "SPEC.md"))
	rows, found := cleanUpTableRows(spec, compositionCleanUpHeading)
	if !found {
		t.Fatalf("docs/SPEC.md has no %q section; the composition row links to it", compositionCleanUpHeading)
	}
	for _, row := range rows {
		t.Errorf("docs/SPEC.md %s lists a departure, so the composition row is not done: %s", compositionCleanUpHeading, row)
	}
}

// compositionCleanUpApproval is the owner's review approving the removal of
// row C1 on PR #3444 (docs/SPEC.md line 6: removing a row needs the owner's
// change; finding #3457).
const compositionCleanUpApproval = "https://github.com/automate-the-things/go-quicbaas/pull/3444#pullrequestreview-6319649842"

// TestCompositionCleanUpRemovalIsOwnerApproved: the composition row's plan
// records the owner's approval of removing row C1 from docs/SPEC.md: the
// 2026-12-02 decision and the review on PR #3444 that approved landing it.
func TestCompositionCleanUpRemovalIsOwnerApproved(t *testing.T) {
	plan := readFile(t, filepath.Join(repoRoot, "docs", "plans", "1648.md"))
	slice, found := sectionText(plan, "## Slices, in order")
	if !found {
		t.Fatal(`docs/plans/1648.md has no "## Slices, in order" section`)
	}
	for _, want := range []string{"owner-approved", "2026-12-02", compositionCleanUpApproval} {
		if !strings.Contains(slice, want) {
			t.Errorf("docs/plans/1648.md does not record the owner's approval of removing row C1: missing %q", want)
		}
	}
}

// sectionText returns the text of spec under heading, up to the next
// heading. found is false when the heading is missing.
func sectionText(spec, heading string) (text string, found bool) {
	lines := strings.Split(spec, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != heading {
			continue
		}
		var body []string
		for _, next := range lines[i+1:] {
			if strings.HasPrefix(strings.TrimSpace(next), "#") {
				break
			}
			body = append(body, next)
		}
		return strings.Join(body, "\n"), true
	}
	return "", false
}

// TestCompositionCleanUpC1StaysRemoved: what row C1 named is gone, so the
// empty table states the code. The `qrdb:` config block, its transport
// constants and defaults, and the remote transport factory behind
// NewShardedClient do not come back.
func TestCompositionCleanUpC1StaysRemoved(t *testing.T) {
	if _, err := os.Stat(filepath.Join(repoRoot, "pkg", "server", "transport_factory.go")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("pkg/server/transport_factory.go, the remote go-qrdb transport factory, exists again (stat: %v)", err)
	}
	for path, gone := range map[string][]string{
		"pkg/config/config.go":         {"type QRDBConfig ", "QRDBTransportGRPC", "QRDBTransportEmbedded"},
		"pkg/config/defaults.go":       {"func DefaultQRDBConfig("},
		"pkg/server/sharded_client.go": {"func NewShardedClient(", "func WithTransportConfig("},
	} {
		text := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(path)))
		for _, symbol := range gone {
			if strings.Contains(text, symbol) {
				t.Errorf("%s carries %q, a removed piece of the remote go-qrdb topology", path, symbol)
			}
		}
	}
}

func TestCleanUpTableRowsReadsOnlyTheNamedTable(t *testing.T) {
	spec := strings.Join([]string{
		"### Storage clean-up",
		"",
		"| # | Departure |",
		"|---|---|",
		"| S1 | storage |",
		"",
		compositionCleanUpHeading,
		"",
		"Prose before the table.",
		"",
		"| # | Departure |",
		"|---|---|",
		"| C1 | dead setting |",
		"| C2 | another |",
		"",
		"Prose after the table.",
		"",
		"## Interfaces",
		"| not | a row |",
	}, "\n")
	rows, found := cleanUpTableRows(spec, compositionCleanUpHeading)
	if !found || len(rows) != 2 || !strings.HasPrefix(rows[0], "| C1 ") || !strings.HasPrefix(rows[1], "| C2 ") {
		t.Fatalf("rows = %q (found %v), want the C1 and C2 rows", rows, found)
	}

	empty := strings.Replace(spec, "| C1 | dead setting |\n| C2 | another |\n", "", 1)
	if rows, found := cleanUpTableRows(empty, compositionCleanUpHeading); !found || len(rows) != 0 {
		t.Fatalf("header-only table: rows = %q (found %v), want none", rows, found)
	}
	if _, found := cleanUpTableRows(spec, "### Missing clean-up"); found {
		t.Fatal("a missing heading was reported found")
	}
}
