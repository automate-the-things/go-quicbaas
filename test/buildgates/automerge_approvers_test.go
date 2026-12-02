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
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// automergeApproverMarkers are the pieces of automerge.yml's approver check
// the tests read; each must occur exactly once.
var (
	automergeApproversDefault = regexp.MustCompile(`\n *APPROVERS=\$\{APPROVERS:-\[\]\}\n`)
	automergeFailClosed       = regexp.MustCompile(`\[ "\$EFFECTIVE_APPROVERS" != '"__invalid__"' \] \|\|\n *die `)
	automergeApproverJQ       = regexp.MustCompile(`(?s)EFFECTIVE_APPROVERS=\$\(jq -nc --arg base "\$APPROVERS" --arg only "\$\{APPROVERS_ONLY:-\}" '\n(.*?)'\)\n`)
)

// automergeApproverProgram returns the jq program automerge.yml runs to set
// EFFECTIVE_APPROVERS, read out of the workflow rather than copied.
func automergeApproverProgram(t *testing.T) string {
	t.Helper()
	src := readFile(t, filepath.Join(workflowsDir, "automerge.yml"))
	for name, re := range map[string]*regexp.Regexp{
		"the APPROVERS default": automergeApproversDefault,
		"the fail-closed test":  automergeFailClosed,
	} {
		if n := len(re.FindAllString(src, -1)); n != 1 {
			t.Fatalf("automerge.yml: %s found %d times, want 1", name, n)
		}
	}
	found := automergeApproverJQ.FindAllStringSubmatch(src, -1)
	if len(found) != 1 {
		t.Fatalf("automerge.yml: the EFFECTIVE_APPROVERS jq program found %d times, want 1", len(found))
	}
	return found[0][1]
}

// effectiveApprovers runs the program as the workflow does, with base and
// only as the two repository variables; a jq error returns "jq-error".
func effectiveApprovers(t *testing.T, program, base, only string) string {
	t.Helper()
	if base == "" {
		base = "[]" // APPROVERS=${APPROVERS:-[]}
	}
	out, err := exec.Command("jq", "-nc", "--arg", "base", base, "--arg", "only", only, program).Output()
	if err != nil {
		return "jq-error"
	}
	return strings.TrimSpace(string(out))
}

// automergeAdmits runs the approval check's `$ok | index($u)` on list ok.
func automergeAdmits(t *testing.T, ok, login string) bool {
	t.Helper()
	out, err := exec.Command("jq", "-nc", "--arg", "u", login, "--argjson", "ok", ok, "$ok | index($u) != null").Output()
	if err != nil {
		t.Fatalf("jq index check on %s: %v", ok, err)
	}
	return strings.TrimSpace(string(out)) == "true"
}

// TestAutomergeApproverList holds the selected approver list to a non-empty
// JSON array of strings: anything else fails closed.
func TestAutomergeApproverList(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatalf("jq is not on PATH: %v", err)
	}
	program := automergeApproverProgram(t)
	const invalid = `"__invalid__"`
	cases := []struct {
		name, base, only, want string
	}{
		{"A1 array accepted", `["codex","claude","codex"]`, "", `["claude","codex"]`},
		{"A2 scalar string fails closed", `"codex"`, "", invalid},
		{"A3 number fails closed", `7`, "", invalid},
		{"A3 object fails closed", `{"a":"codex"}`, "", invalid},
		{"A3 null fails closed", `null`, "", invalid},
		{"A3 true fails closed", `true`, "", invalid},
		{"A3 empty array fails closed", `[]`, "", invalid},
		{"A3 non-string member fails closed", `["codex",1]`, "", invalid},
		{"A3 not JSON fails closed", `codex`, "", invalid},
		{"A3 unset fails closed", ``, "", invalid},
		{"B1 override accepted alone", `"codex"`, `["infra"]`, `["infra"]`},
		{"B1 override over a valid base", `["codex"]`, `["infra"]`, `["infra"]`},
		{"B2 override scalar fails closed", `["codex"]`, `"infra"`, invalid},
		{"B2 override empty array fails closed", `["codex"]`, `[]`, invalid},
		{"B2 override non-string member fails closed", `["codex"]`, `["infra",null]`, invalid},
		{"B2 override not JSON fails closed", `["codex"]`, `infra`, invalid},
	}
	for _, c := range cases {
		if got := effectiveApprovers(t, program, c.base, c.only); got != c.want {
			t.Errorf("%s: base %q only %q: got %s, want %s", c.name, c.base, c.only, got, c.want)
		}
	}
	ok := effectiveApprovers(t, program, `["codex","claude"]`, "")
	if ok != `["claude","codex"]` {
		t.Fatalf("C: accepted list is %s, want [\"claude\",\"codex\"]", ok)
	}
	if !automergeAdmits(t, ok, "codex") {
		t.Errorf("C: exact login codex is not admitted by %s", ok)
	}
	if automergeAdmits(t, ok, "code") {
		t.Errorf("C: prefix code is admitted by %s", ok)
	}
}

// TestAutomergeHeaderVersion holds automerge.yml to template v13.6 and to the
// `if` form of the fail-closed check.
func TestAutomergeHeaderVersion(t *testing.T) {
	src := readFile(t, filepath.Join(workflowsDir, "automerge.yml"))
	first, _, _ := strings.Cut(src, "\n")
	if !strings.HasPrefix(first, "# automerge v13.6") {
		t.Errorf("automerge.yml line 1 is %q, want it to start with %q", first, "# automerge v13.6")
	}
	if strings.Contains(src, `[ -n "${AGENT_DOMAIN:-}" ] &&`) {
		t.Errorf("automerge.yml still has the `A && B || C` fail-closed check; want the `if ... fi` form")
	}
}
