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
	"bufio"
	"go/build/constraint"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// ciCoverageDoc names the CI job of every suite outside the gating jobs'
// default runs, or why it stays out of CI (#3438).
const ciCoverageDoc = "docs/testing/ci-coverage.md"

// integrationTaggedOutsideLeg are the packages outside test/integration with
// integration-only tests that make unit-pass-integration-tagged does not run,
// each with the place that runs them or the reason none does.
var integrationTaggedOutsideLeg = map[string]string{
	// The compose command's CMD_E2E_PKGS: the rest1-2 integration shard.
	"cmd/quicbaasd": "github.com/jeremyhahn/go-quicbaas/cmd/quicbaasd",
	// A privileged container with a local registry and cgo: make
	// integration-test-containerruntime, run by no CI job.
	"internal/containerruntime": "",
	// Their integration-only tests are not confirmed to pass under the full
	// tag set yet, so no CI job runs them (#3438).
	"pkg/sdlc":           "",
	"pkg/server":         "",
	"pkg/storage/file":   "",
	"pkg/storage/memory": "",
	"pkg/watch":          "",
	"test/benchmark":     "",
	// The arm64-node-roles job runs this test on Linux ARM64.
	"test/arm64-node-roles": "",
}

// needsIntegrationTag reports whether a //go:build expression holds with the
// integration tag set (and every other tag set, or every other tag unset) but
// fails in both of those assignments once integration is unset: the file
// builds only in an integration run.
func needsIntegrationTag(expr constraint.Expr) bool {
	builds := false
	for _, others := range []bool{true, false} {
		if expr.Eval(func(tag string) bool { return tag == "integration" || others }) {
			builds = true
		}
		if expr.Eval(func(tag string) bool { return tag != "integration" && others }) {
			return false
		}
	}
	return builds
}

// fileNeedsIntegrationTag reads the //go:build line of a Go file.
func fileNeedsIntegrationTag(t *testing.T, path string) bool {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || (strings.HasPrefix(line, "//") && !constraint.IsGoBuild(line)) {
			continue
		}
		if !constraint.IsGoBuild(line) {
			return false
		}
		expr, err := constraint.Parse(line)
		if err != nil {
			t.Fatalf("%s: parse %q: %v", path, line, err)
		}
		return needsIntegrationTag(expr)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return false
}

// integrationTaggedPackages lists, relative to the repository root, the
// directories outside test/integration, sdk and the frontend holding a test
// file that builds only with the integration tag.
func integrationTaggedPackages(t *testing.T) []string {
	t.Helper()
	skip := map[string]bool{".git": true, "node_modules": true, "vendor": true, "sdk": true, "testdata": true}
	seen := map[string]bool{}
	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if skip[d.Name()] || rel == "test/integration" || (rel != "." && strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(rel, "_test.go") && fileNeedsIntegrationTag(t, path) {
			seen[filepath.ToSlash(filepath.Dir(rel))] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the repository: %v", err)
	}
	var pkgs []string
	for p := range seen {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	return pkgs
}

// makeVar prints a Makefile variable.
func makeVar(t *testing.T, name string) string {
	t.Helper()
	cmd := exec.Command("make", "-s", "--no-print-directory", "print-"+name, "GO_BUILD_TAGS=")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("make print-%s: %v", name, err)
	}
	return strings.TrimSpace(string(out))
}

func TestNeedsIntegrationTag(t *testing.T) {
	cases := map[string]bool{
		"//go:build integration":                       true,
		"//go:build integration && linux && cgo":       true,
		"//go:build integration && rag":                true,
		"//go:build !integration":                      false,
		"//go:build !integration && rest":              false,
		"//go:build integration || rest":               false,
		"//go:build rag":                               false,
		"//go:build !integration && hashicorpmetrics":  false,
		"//go:build (integration && rag) || desktop":   false,
		"//go:build integration && (rest || rag)":      true,
		"//go:build integration && !race && !windows":  true,
		"//go:build !(integration) || integration_old": false,
	}
	for line, want := range cases {
		expr, err := constraint.Parse(line)
		if err != nil {
			t.Fatalf("parse %q: %v", line, err)
		}
		if got := needsIntegrationTag(expr); got != want {
			t.Errorf("needsIntegrationTag(%q) = %v; want %v", line, got, want)
		}
	}
}

// TestIntegrationTaggedPackagesRunInCI proves every package outside
// test/integration with integration-only tests is run by a CI job, or is
// named with its reason (#3438): unit-pass-integration-tagged (a ci.yml
// unit-pass leg) tests INTEGRATION_TAGGED_PKGS under the integration tag, the
// rest1-2 shard runs cmd/quicbaasd, and docs/testing/ci-coverage.md names every
// such package.
func TestIntegrationTaggedPackagesRunInCI(t *testing.T) {
	pkgs := integrationTaggedPackages(t)
	if len(pkgs) < 5 {
		t.Fatalf("found %d integration-tagged packages outside test/integration (%v); the walk is broken", len(pkgs), pkgs)
	}

	var leg []string
	for _, p := range strings.Fields(makeVar(t, "INTEGRATION_TAGGED_PKGS")) {
		leg = append(leg, strings.TrimSuffix(strings.TrimPrefix(p, "./"), "/"))
	}
	if !slices.Contains(strings.Fields(makeVar(t, "UNIT_PASSES")), "unit-pass-integration-tagged") {
		t.Error("UNIT_PASSES has no unit-pass-integration-tagged leg: no CI job runs INTEGRATION_TAGGED_PKGS")
	}
	tags := strings.Fields(makeVar(t, "INTEGRATION_TAGGED_TEST_TAGS"))
	if !slices.Contains(tags, "integration") || slices.Contains(tags, "!integration") {
		t.Errorf("INTEGRATION_TAGGED_TEST_TAGS = %v; want integration and no !integration", tags)
	}

	compose := readFile(t, filepath.Join(repoRoot, "test", "integration", "docker-compose.integration.yml"))
	doc := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(ciCoverageDoc)))
	for _, p := range pkgs {
		if !strings.Contains(doc, "`"+p+"`") {
			t.Errorf("%s does not name `%s`, which has integration-only tests", ciCoverageDoc, p)
		}
		inLeg := slices.Contains(leg, p)
		where, outside := integrationTaggedOutsideLeg[p]
		switch {
		case inLeg && outside:
			t.Errorf("%s is in INTEGRATION_TAGGED_PKGS and in integrationTaggedOutsideLeg; want one", p)
		case !inLeg && !outside:
			t.Errorf("%s has integration-only tests that no CI job runs: add it to INTEGRATION_TAGGED_PKGS or, with its reason, to integrationTaggedOutsideLeg and %s", p, ciCoverageDoc)
		case outside && where != "" && !strings.Contains(compose, where):
			t.Errorf("%s: the integration compose command no longer runs %s", p, where)
		}
	}
	for _, p := range leg {
		if !slices.Contains(pkgs, p) {
			t.Errorf("INTEGRATION_TAGGED_PKGS names %s, which holds no integration-only test", p)
		}
	}
	for p := range integrationTaggedOutsideLeg {
		if !slices.Contains(pkgs, p) {
			t.Errorf("integrationTaggedOutsideLeg names %s, which holds no integration-only test", p)
		}
	}
}
