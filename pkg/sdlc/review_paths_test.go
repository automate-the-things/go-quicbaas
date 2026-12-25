// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package sdlc

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const quicbaasReviewPaths = `# go-quicbaas security-review paths
go-quicbaas pkg/server/
go-quicbaas pkg/iam/
go-quicbaas pkg/security/
go-quicbaas pkg/api/rest/
go-quicbaas pkg/api/grpc/
go-quicbaas pkg/api/quic/
go-quicbaas pkg/api/mcp/
go-quicbaas pkg/api/unix/
go-quicbaas pkg/api/websocket/
go-quicbaas pkg/api/sealedwindow/
`

// SF-VG-05: the list is one `<repository> <path>` entry per line; blank and
// `#` lines are skipped and a malformed line is refused by its number.
func TestSF_VG_05_ParseSecurityReviewPaths(t *testing.T) {
	got, err := ParseSecurityReviewPaths("\n  # comment\n   go-quicbaas   pkg/iam/  \n\n* **\r\ngo-xkms cmd/main.go\n")
	if err != nil {
		t.Fatalf("ParseSecurityReviewPaths: %v", err)
	}
	want := []SecurityReviewPath{
		{Repo: "go-quicbaas", Path: "pkg/iam/"},
		{Repo: "*", Path: "**"},
		{Repo: "go-xkms", Path: "cmd/main.go"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseSecurityReviewPaths = %+v, want %+v", got, want)
	}

	if got, err := ParseSecurityReviewPaths(quicbaasReviewPaths); err != nil || len(got) != 10 {
		t.Fatalf("ParseSecurityReviewPaths(go-quicbaas) = %d entries, %v; want 10, nil", len(got), err)
	}
	if got, err := ParseSecurityReviewPaths(" \n# only a comment\n"); err != nil || len(got) != 0 {
		t.Fatalf("ParseSecurityReviewPaths(empty) = %+v, %v; want none, nil", got, err)
	}

	bad := []struct {
		name string
		text string
		line string
	}{
		{"one field", "go-quicbaas pkg/iam/\ngo-quicbaas\n", "line 2"},
		{"three fields", "# c\n\ngo-quicbaas pkg/iam/ extra\n", "line 3"},
		{"bad repository", "go/quicbaas pkg/iam/\n", "line 1"},
		{"bad repository char", "ok pkg/\nrepo$ pkg/\n", "line 2"},
	}
	for _, tc := range bad {
		_, err := ParseSecurityReviewPaths(tc.text)
		var inv *InvalidInputError
		if !errors.As(err, &inv) {
			t.Errorf("%s: err = %v, want *InvalidInputError", tc.name, err)
			continue
		}
		if !strings.Contains(inv.Message, tc.line) {
			t.Errorf("%s: Message = %q, want it to name %q", tc.name, inv.Message, tc.line)
		}
	}
}

// SF-VG-05, SF-D-21: a change touching a security-review path, by its new or
// previous name, needs the code-review label; no other change does. A
// repository with no entry, and an empty change, fail closed.
func TestSF_VG_05_MatchSecurityReviewPaths(t *testing.T) {
	quicbaas, err := ParseSecurityReviewPaths(quicbaasReviewPaths)
	if err != nil {
		t.Fatalf("ParseSecurityReviewPaths: %v", err)
	}
	cases := []struct {
		name    string
		repo    string
		changed []ChangedPath
		entries []SecurityReviewPath
		want    bool
		rule    string // a substring of one match's Rule, when want
	}{
		{"iam entry", "go-quicbaas", []ChangedPath{{Path: "pkg/iam/x.go"}}, quicbaas, true, "go-quicbaas pkg/iam/"},
		{"sdlc not listed", "go-quicbaas", []ChangedPath{{Path: "pkg/sdlc/x.go"}}, quicbaas, false, ""},
		{"workflow", "go-quicbaas", []ChangedPath{{Path: ".github/workflows/ci.yml"}}, quicbaas, true, "built-in"},
		{"go.sum", "go-quicbaas", []ChangedPath{{Path: "go.sum"}}, quicbaas, true, "built-in"},
		{"nested go.mod", "go-quicbaas", []ChangedPath{{Path: "sdk/go/go.mod"}}, quicbaas, true, "built-in"},
		{"Makefile", "go-quicbaas", []ChangedPath{{Path: "Makefile"}}, quicbaas, true, "built-in"},
		{"release script", "go-quicbaas", []ChangedPath{{Path: "scripts/release-tag.sh"}}, quicbaas, true, "built-in"},
		{"rename out of iam", "go-quicbaas", []ChangedPath{{Path: "pkg/sdlc/a.go", Previous: "pkg/iam/a.go"}}, quicbaas, true, "go-quicbaas pkg/iam/"},
		{"star repository", "go-xkms", []ChangedPath{{Path: "pkg/x/y.go"}}, []SecurityReviewPath{{Repo: "*", Path: "pkg/x/"}}, true, "* pkg/x/"},
		{"star star path", "go-xkms", []ChangedPath{{Path: "README.md"}}, []SecurityReviewPath{{Repo: "go-xkms", Path: "**"}}, true, "go-xkms **"},
		{"exact file", "go-xkms", []ChangedPath{{Path: "cmd/main.go"}}, []SecurityReviewPath{{Repo: "go-xkms", Path: "cmd/main.go"}}, true, "go-xkms cmd/main.go"},
		{"exact file longer path", "go-xkms", []ChangedPath{{Path: "cmd/main.go.bak"}}, []SecurityReviewPath{{Repo: "go-xkms", Path: "cmd/main.go"}}, false, ""},
		{"other repository entry", "go-xkms", []ChangedPath{{Path: "pkg/iam/x.go"}}, append([]SecurityReviewPath{{Repo: "go-xkms", Path: "cmd/"}}, quicbaas...), false, ""},
		{"no entry fails closed", "go-qrdb", []ChangedPath{{Path: "README.md"}}, quicbaas, true, "fails closed"},
		{"nil entries fail closed", "go-quicbaas", []ChangedPath{{Path: "README.md"}}, nil, true, "fails closed"},
		{"empty change fails closed", "go-quicbaas", nil, quicbaas, true, "fails closed"},
	}
	for _, tc := range cases {
		changedBefore := append([]ChangedPath(nil), tc.changed...)
		entriesBefore := append([]SecurityReviewPath(nil), tc.entries...)

		got, matches := MatchSecurityReviewPaths(tc.repo, tc.changed, tc.entries)
		if got != tc.want {
			t.Errorf("%s: needsReview = %v, want %v (matches %+v)", tc.name, got, tc.want, matches)
			continue
		}
		if !tc.want {
			if len(matches) != 0 {
				t.Errorf("%s: matches = %+v, want none", tc.name, matches)
			}
		} else {
			found := false
			for _, m := range matches {
				if strings.Contains(m.Rule, tc.rule) {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: matches = %+v, want a Rule containing %q", tc.name, matches, tc.rule)
			}
		}
		if !reflect.DeepEqual(tc.changed, changedBefore) || !reflect.DeepEqual(tc.entries, entriesBefore) {
			t.Errorf("%s: MatchSecurityReviewPaths modified its inputs", tc.name)
		}
	}

	// The match names the path (by the name that matched) and the entry.
	_, matches := MatchSecurityReviewPaths("go-quicbaas",
		[]ChangedPath{{Path: "pkg/sdlc/a.go", Previous: "pkg/iam/a.go"}, {Path: "docs/x.md"}}, quicbaas)
	want := []SecurityReviewMatch{{Path: "pkg/iam/a.go", Rule: "go-quicbaas pkg/iam/"}}
	if !reflect.DeepEqual(matches, want) {
		t.Fatalf("matches = %+v, want %+v", matches, want)
	}
	_, matches = MatchSecurityReviewPaths("go-quicbaas", []ChangedPath{{Path: "go.sum"}}, quicbaas)
	if len(matches) != 1 || matches[0].Path != "go.sum" || !strings.Contains(matches[0].Rule, "built-in") {
		t.Fatalf("go.sum matches = %+v, want one built-in match naming go.sum", matches)
	}
}
