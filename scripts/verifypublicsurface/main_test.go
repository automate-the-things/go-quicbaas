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

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/publicsurface"
	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

// fakeRunner answers each guard by name and records what it was asked to run.
type fakeRunner struct {
	results map[string]Result
	ran     []string
}

func (f *fakeRunner) Run(_ context.Context, g publicsurface.Guard) Result {
	f.ran = append(f.ran, g.Name)
	r, ok := f.results[g.Name]
	if !ok {
		return Result{Outcome: Failed, Detail: "no fake result for " + g.Name}
	}
	return r
}

func surface(name string, guards ...string) publicsurface.Surface {
	s := publicsurface.Surface{Name: name, Version: "v1"}
	for _, g := range guards {
		s.Guards = append(s.Guards, publicsurface.Guard{Name: g, Make: g})
	}
	return s
}

func contract(name string, level publicsurface.Level, guards ...string) publicsurface.Contract {
	c := publicsurface.Contract{Name: name, Level: level}
	for _, g := range guards {
		c.Guards = append(c.Guards, publicsurface.Guard{Name: g, Make: g})
	}
	return c
}

func runGate(t *testing.T, table Table, r Runner) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := run(context.Background(), table, r, &out)
	return code, out.String()
}

// TestRun_SkippedGuardFails checks that a surface guard that was skipped, or
// whose test did not run, fails the gate exactly as a failing one does, and
// that a surface with no guard fails it too.
func TestRun_SkippedGuardFails(t *testing.T) {
	t.Run("skipped", func(t *testing.T) {
		r := &fakeRunner{results: map[string]Result{
			"good":    {Outcome: Passed},
			"skipper": {Outcome: Skipped, Detail: "TestX was skipped"},
		}}
		code, out := runGate(t, Table{Surfaces: []publicsurface.Surface{surface("s", "good", "skipper")}}, r)
		if code != gate.ExitFindings {
			t.Fatalf("exit %d, want %d; output:\n%s", code, gate.ExitFindings, out)
		}
		for _, want := range []string{"SKIP surface s: skipper", "TestX was skipped", "surface s: skipper SKIP"} {
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		}
		if len(r.ran) != 2 {
			t.Errorf("ran %v, want both guards", r.ran)
		}
	})
	t.Run("all pass", func(t *testing.T) {
		r := &fakeRunner{results: map[string]Result{"good": {Outcome: Passed}}}
		code, out := runGate(t, Table{Surfaces: []publicsurface.Surface{surface("s", "good")}}, r)
		if code != gate.ExitClean {
			t.Fatalf("exit %d, want %d; output:\n%s", code, gate.ExitClean, out)
		}
	})
	t.Run("no guard", func(t *testing.T) {
		code, out := runGate(t, Table{Surfaces: []publicsurface.Surface{surface("bare")}}, &fakeRunner{})
		if code != gate.ExitFindings || !strings.Contains(out, "surface bare: no guard") {
			t.Fatalf("exit %d, want %d naming the bare surface; output:\n%s", code, gate.ExitFindings, out)
		}
	})
	t.Run("empty table", func(t *testing.T) {
		code, out := runGate(t, Table{}, &fakeRunner{})
		if code != gate.ExitFindings {
			t.Fatalf("exit %d, want %d; output:\n%s", code, gate.ExitFindings, out)
		}
	})
	t.Run("go test skip", func(t *testing.T) {
		root := testModule(t)
		r := ExecRunner{Root: root}
		for _, c := range []struct {
			name  string
			tests []string
			want  Outcome
		}{
			{"a passing test", []string{"TestPasses"}, Passed},
			{"a skipped test", []string{"TestPasses", "TestSkips"}, Skipped},
			{"a test that does not exist", []string{"TestPasses", "TestAbsent"}, Skipped},
			{"a test the tags leave out", []string{"TestTagged"}, Skipped},
			{"a failing test", []string{"TestFails"}, Failed},
		} {
			t.Run(c.name, func(t *testing.T) {
				g := publicsurface.Guard{Name: c.name, Package: "./fixture", Tests: c.tests}
				res := r.Run(context.Background(), g)
				if res.Outcome != c.want {
					t.Fatalf("outcome %s, want %s; detail:\n%s", res.Outcome, c.want, res.Detail)
				}
				code, out := runGate(t, Table{Surfaces: []publicsurface.Surface{{Name: "s", Version: "v1", Guards: []publicsurface.Guard{g}}}}, r)
				if wantCode := map[bool]int{true: gate.ExitClean, false: gate.ExitFindings}[c.want == Passed]; code != wantCode {
					t.Fatalf("gate exit %d, want %d; output:\n%s", code, wantCode, out)
				}
			})
		}
		t.Run("the tags let it in", func(t *testing.T) {
			g := publicsurface.Guard{Name: "tagged", Package: "./fixture", Tags: "fixturetag", Tests: []string{"TestTagged"}}
			if res := r.Run(context.Background(), g); res.Outcome != Passed {
				t.Fatalf("outcome %s, want PASS; detail:\n%s", res.Outcome, res.Detail)
			}
		})
		t.Run("a package that does not build", func(t *testing.T) {
			g := publicsurface.Guard{Name: "broken", Package: "./broken", Tests: []string{"TestBroken"}}
			res := r.Run(context.Background(), g)
			if res.Outcome == Passed {
				t.Fatalf("outcome PASS for a package that does not compile; detail:\n%s", res.Detail)
			}
		})
	})
}

// TestRun_MakeGuard checks the Makefile kind of guard against a real make: a
// target that exits non-zero fails, and the guard's variables reach it.
func TestRun_MakeGuard(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "Makefile"), "ok:\n\t@true\nbad:\n\t@echo the guard found a break; false\n"+
		"strict:\n\t@test \"$(STRICT)\" = 1\n")
	r := ExecRunner{Root: root}
	for _, c := range []struct {
		guard publicsurface.Guard
		want  Outcome
	}{
		{publicsurface.Guard{Name: "ok", Make: "ok"}, Passed},
		{publicsurface.Guard{Name: "bad", Make: "bad"}, Failed},
		{publicsurface.Guard{Name: "missing", Make: "no-such-target"}, Failed},
		{publicsurface.Guard{Name: "strict", Make: "strict", Vars: []string{"STRICT=1"}}, Passed},
		{publicsurface.Guard{Name: "lax", Make: "strict"}, Failed},
		{publicsurface.Guard{Name: "neither"}, Failed},
		{publicsurface.Guard{Name: "both", Make: "ok", Package: "./x", Tests: []string{"TestX"}}, Failed},
	} {
		res := r.Run(context.Background(), c.guard)
		if res.Outcome != c.want {
			t.Errorf("guard %s: outcome %s, want %s; detail:\n%s", c.guard.Name, res.Outcome, c.want, res.Detail)
		}
		if c.guard.Name == "bad" && !strings.Contains(res.Detail, "the guard found a break") {
			t.Errorf("guard bad: detail lacks the target's output:\n%s", res.Detail)
		}
	}
}

// TestRun_PreviewReportsStableFails checks the levels: a failing guard of a
// preview contract is reported and the gate passes; the same failure on a
// stable contract fails it. An unknown level fails, and a stable contract with
// no guard fails only from the freeze.
func TestRun_PreviewReportsStableFails(t *testing.T) {
	r := func() *fakeRunner {
		return &fakeRunner{results: map[string]Result{
			"surface-guard": {Outcome: Passed},
			"breaks":        {Outcome: Failed, Detail: "field 2 was deleted"},
			"skips":         {Outcome: Skipped, Detail: "TestY did not run"},
		}}
	}
	surfaces := []publicsurface.Surface{surface("s", "surface-guard")}

	t.Run("preview reports", func(t *testing.T) {
		code, out := runGate(t, Table{Surfaces: surfaces, Contracts: []publicsurface.Contract{
			contract("p", publicsurface.Preview, "breaks", "skips"),
		}}, r())
		if code != gate.ExitClean {
			t.Fatalf("exit %d, want %d; output:\n%s", code, gate.ExitClean, out)
		}
		for _, want := range []string{"REPORT contract p (preview): breaks FAIL", "field 2 was deleted", "REPORT contract p (preview): skips SKIP"} {
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		}
	})
	for _, guard := range []string{"breaks", "skips"} {
		t.Run("stable fails on "+guard, func(t *testing.T) {
			code, out := runGate(t, Table{Surfaces: surfaces, Contracts: []publicsurface.Contract{
				contract("st", publicsurface.Stable, guard),
			}}, r())
			if code != gate.ExitFindings || !strings.Contains(out, "contract st (stable): "+guard) {
				t.Fatalf("exit %d, want %d naming the stable contract; output:\n%s", code, gate.ExitFindings, out)
			}
		})
	}
	t.Run("unknown level", func(t *testing.T) {
		code, out := runGate(t, Table{Surfaces: surfaces, Contracts: []publicsurface.Contract{
			contract("u", "beta", "surface-guard"),
		}}, r())
		if code != gate.ExitFindings {
			t.Fatalf("exit %d, want %d; output:\n%s", code, gate.ExitFindings, out)
		}
	})
	t.Run("stable with no guard", func(t *testing.T) {
		table := Table{Surfaces: surfaces, Contracts: []publicsurface.Contract{contract("st", publicsurface.Stable)}}
		code, out := runGate(t, table, r())
		if code != gate.ExitClean || !strings.Contains(out, "NOTE contract st (stable): no guard yet") {
			t.Fatalf("before the freeze: exit %d, want %d with a note; output:\n%s", code, gate.ExitClean, out)
		}
		table.FreezeRelease = "v1.0.0-rc.1"
		code, out = runGate(t, table, r())
		if code != gate.ExitFindings {
			t.Fatalf("after the freeze: exit %d, want %d; output:\n%s", code, gate.ExitFindings, out)
		}
	})
}

// testModule writes a throwaway module whose ./fixture package has a passing,
// a skipping, a failing and a tag-gated test, and whose ./broken package does
// not compile.
func testModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.test/fixture\n\ngo 1.21\n")
	writeFile(t, filepath.Join(root, "fixture", "fixture_test.go"), `package fixture

import "testing"

func TestPasses(t *testing.T) {}
func TestSkips(t *testing.T)  { t.Skip("not here") }
func TestFails(t *testing.T)  { t.Fatal("broken") }
`)
	writeFile(t, filepath.Join(root, "fixture", "tagged_test.go"), `//go:build fixturetag

package fixture

import "testing"

func TestTagged(t *testing.T) {}
`)
	writeFile(t, filepath.Join(root, "broken", "broken_test.go"), `package broken

import "testing"

func TestBroken(t *testing.T) { undefined() }
`)
	return root
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
