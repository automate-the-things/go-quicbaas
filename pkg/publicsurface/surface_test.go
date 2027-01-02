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

package publicsurface

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// repoRoot is the module root, two directories above this package.
const repoRoot = "../.."

var (
	majorVersion = regexp.MustCompile(`^v[1-9][0-9]*$`)
	makeVar      = regexp.MustCompile(`^[A-Z][A-Z0-9_]*=.+$`)
	protoPackage = regexp.MustCompile(`(?m)^package ([a-z0-9_.]+);`)
)

// TestSurfaces_EveryEntryHasVersionAndGuard checks that every surface names
// its major version and at least one guard the gate can run: a Makefile target
// the Makefile declares, or tests that exist in the package named. A guard
// that names nothing runnable would pass by not running.
func TestSurfaces_EveryEntryHasVersionAndGuard(t *testing.T) {
	makefile, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read the Makefile: %v", err)
	}
	all := Surfaces()
	if len(all) == 0 {
		t.Fatal("Surfaces() is empty")
	}
	seen := map[string]bool{}
	for _, s := range all {
		if s.Name == "" || s.Description == "" {
			t.Errorf("surface %+v has no name or no description", s)
		}
		if seen[s.Name] {
			t.Errorf("surface %q is listed twice", s.Name)
		}
		seen[s.Name] = true
		if !majorVersion.MatchString(s.Version) {
			t.Errorf("surface %q: version %q is not a major version (v1, v2, ...)", s.Name, s.Version)
		}
		if len(s.Guards) == 0 {
			t.Errorf("surface %q has no guard", s.Name)
		}
		for _, g := range s.Guards {
			checkGuard(t, s.Name, g, string(makefile))
		}
	}
}

// checkGuard fails t unless g is exactly one runnable kind of guard.
func checkGuard(t *testing.T, owner string, g Guard, makefile string) {
	t.Helper()
	if g.Name == "" {
		t.Errorf("%s: a guard has no name: %+v", owner, g)
	}
	isMake, isTests := g.Make != "", len(g.Tests) > 0
	switch {
	case isMake == isTests:
		t.Errorf("%s: guard %q must name a Makefile target or tests, not both or neither", owner, g.Name)
	case isMake:
		target := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(g.Make) + `:`)
		if !target.MatchString(makefile) {
			t.Errorf("%s: guard %q names target %q, which the Makefile does not declare", owner, g.Name, g.Make)
		}
		for _, v := range g.Vars {
			if !makeVar.MatchString(v) {
				t.Errorf("%s: guard %q: variable %q is not NAME=value", owner, g.Name, v)
			}
		}
		if g.Package != "" || g.Tags != "" {
			t.Errorf("%s: guard %q is a Makefile target and names a package or tags", owner, g.Name)
		}
	default:
		if len(g.Vars) > 0 {
			t.Errorf("%s: guard %q runs tests and names make variables", owner, g.Name)
		}
		checkTestsExist(t, owner, g)
	}
}

// checkTestsExist fails t unless every test g names is declared in a _test.go
// file of g's package.
func checkTestsExist(t *testing.T, owner string, g Guard) {
	t.Helper()
	if !strings.HasPrefix(g.Package, "./") {
		t.Errorf("%s: guard %q: package %q is not ./-relative", owner, g.Name, g.Package)
		return
	}
	files, err := filepath.Glob(filepath.Join(repoRoot, g.Package, "*_test.go"))
	if err != nil || len(files) == 0 {
		t.Errorf("%s: guard %q: package %q has no test files (%v)", owner, g.Name, g.Package, err)
		return
	}
	var src strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		src.Write(b)
	}
	for _, name := range g.Tests {
		decl := regexp.MustCompile(`(?m)^func ` + regexp.QuoteMeta(name) + `\(t \*testing\.T\)`)
		if !decl.MatchString(src.String()) {
			t.Errorf("%s: guard %q names test %s, which %s does not declare", owner, g.Name, name, g.Package)
		}
	}
}

// TestSurfaces_VersionsMatchWhatIsServed checks the listed versions against the
// surfaces themselves: every proto package ends in the gRPC surface's version
// and every /api/ route of the route golden is under the REST surface's.
func TestSurfaces_VersionsMatchWhatIsServed(t *testing.T) {
	versions := map[string]string{}
	for _, s := range Surfaces() {
		versions[s.Name] = s.Version
	}

	protos, err := filepath.Glob(filepath.Join(repoRoot, "api/proto/*.proto"))
	if err != nil {
		t.Fatal(err)
	}
	nested, err := filepath.Glob(filepath.Join(repoRoot, "api/proto/*/*.proto"))
	if err != nil {
		t.Fatal(err)
	}
	protos = append(protos, nested...)
	if len(protos) == 0 {
		t.Fatal("no .proto files under api/proto")
	}
	for _, p := range protos {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		m := protoPackage.FindSubmatch(b)
		if m == nil {
			t.Errorf("%s declares no package", p)
			continue
		}
		if !strings.HasSuffix(string(m[1]), "."+versions["grpc-protos"]) {
			t.Errorf("%s: package %s is not at grpc-protos version %q", p, m[1], versions["grpc-protos"])
		}
	}

	golden, err := os.ReadFile(filepath.Join(repoRoot, "pkg/api/rest/testdata/route_surface.golden"))
	if err != nil {
		t.Fatal(err)
	}
	prefix := "/api/" + versions["rest-routes"] + "/"
	apiRoutes := 0
	for _, line := range strings.Split(string(golden), "\n") {
		_, route, ok := strings.Cut(line, " ")
		if !ok || !strings.HasPrefix(route, "/api/") {
			continue
		}
		apiRoutes++
		if !strings.HasPrefix(route, prefix) {
			t.Errorf("route %q is not under %s", route, prefix)
		}
	}
	if apiRoutes == 0 {
		t.Error("route_surface.golden lists no /api/ route")
	}
}

// TestContracts_ListAndVersions checks the extension contracts against the list
// SPEC row public-surface-stability gives, each at its version.
// TestSurfaces_RouteGuardsCoverBothBuilds checks that the route goldens are
// guarded in the build without the RAG routes and in the one with them: under
// the tag rest alone those routes are compiled out, and the default build
// serves them.
func TestSurfaces_RouteGuardsCoverBothBuilds(t *testing.T) {
	goldens := []string{"TestRouteSurfaceParity", "TestRoutes_FrozenPermissionsGolden"}
	names := map[string]string{"rest": "without RAG", "rest,rag": "with RAG"}
	seen := map[string]int{}
	for _, s := range Surfaces() {
		if s.Name != "rest-routes" {
			continue
		}
		for _, g := range s.Guards {
			if g.Package != "./pkg/api/rest" {
				continue
			}
			seen[g.Tags]++
			if !slices.Equal(g.Tests, goldens) {
				t.Errorf("guard %q runs %v, want %v", g.Name, g.Tests, goldens)
			}
			if want, ok := names[g.Tags]; !ok || !strings.Contains(g.Name, want) {
				t.Errorf("guard %q (tags %s) does not say which build it covers, want %q", g.Name, g.Tags, want)
			}
		}
	}
	for tags := range names {
		if seen[tags] != 1 {
			t.Errorf("%d route guards run with the tags %s, want 1", seen[tags], tags)
		}
	}
}

func TestContracts_ListAndVersions(t *testing.T) {
	want := map[string]string{
		"plugin-namespace-rules":         "v1",
		"unit-runtime":                   "v1",
		"change-feed-semantics":          "v1",
		"manifest-permission-vocabulary": "v1",
		"plugin-host-api":                "v1",
		"plugin-manifest-schema":         "v1",
		"extension-host-protocol":        "v1",
		"call-context":                   "v1",
		"kind-registration":              "v1",
		"package-format":                 "v1",
		"signature-chain":                "v1",
		"grant-record":                   "v1",
		"admission-policy-kind":          "v1",
		"grant-policy-kind":              "v1",
		"provider-contracts":             "v1",
		"mcp-tool-records":               "v1",
		"command-table-records":          "v1",
		"catalog-records":                "v1",
	}
	got := map[string]string{}
	for _, c := range Contracts() {
		if _, dup := got[c.Name]; dup {
			t.Errorf("contract %q is listed twice", c.Name)
		}
		got[c.Name] = c.Version
		if c.Description == "" {
			t.Errorf("contract %q has no description", c.Name)
		}
		if !majorVersion.MatchString(c.Version) {
			t.Errorf("contract %q: version %q is not a major version (v1, v2, ...)", c.Name, c.Version)
		}
	}
	for name, version := range want {
		if got[name] != version {
			t.Errorf("contract %q: version %q, want %q", name, got[name], version)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("contract %q is not one the SPEC row lists", name)
		}
	}
}

// TestFreezeRelease_EmptyBeforeTheFreeze pins that no release has frozen the
// surfaces yet; setting it is the freeze's own change.
// TestContracts_EveryOneIsStable checks the level SPEC row
// public-surface-stability gives: at version 1 every contract is stable.
func TestContracts_EveryOneIsStable(t *testing.T) {
	for _, c := range Contracts() {
		if c.Version != "v1" || c.Level != LevelStable {
			t.Errorf("contract %q is %q at %q, want %q at v1", c.Name, c.Level, c.Version, LevelStable)
		}
	}
}

func TestFreezeRelease_EmptyBeforeTheFreeze(t *testing.T) {
	if FreezeRelease != "" {
		t.Fatalf("FreezeRelease = %q before the version 1 release-candidate freeze", FreezeRelease)
	}
}

// TestTable_CallersCannotChangeIt checks that Surfaces and Contracts hand out
// copies: a caller that edits what it got does not edit the table.
func TestTable_CallersCannotChangeIt(t *testing.T) {
	s := Surfaces()
	s[0].Version = "v9"
	s[0].Guards[0].Name = "changed"
	if len(s[0].Guards[0].Tests) > 0 {
		s[0].Guards[0].Tests[0] = "changed"
	}
	again := Surfaces()
	if again[0].Version == "v9" || again[0].Guards[0].Name == "changed" ||
		(len(again[0].Guards[0].Tests) > 0 && again[0].Guards[0].Tests[0] == "changed") {
		t.Fatal("editing the result of Surfaces() changed the table")
	}
	c := Contracts()
	c[0].Version = "v9"
	if Contracts()[0].Version == "v9" {
		t.Fatal("editing the result of Contracts() changed the table")
	}
}
