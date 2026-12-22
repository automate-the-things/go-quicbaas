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

// Command verifypublicsurface runs the guard of every entry of the public
// surface table (pkg/publicsurface) and fails the build when a surface's guard
// fails (SPEC row public-surface-stability, #3527).
//
// A SKIPPED GUARD FAILS. A guard that did not look has not passed: a Makefile
// target must exit non-zero when it cannot check (make proto-breaking without
// buf), and a Go-test guard passes only when every test it names ran and
// passed; one that is skipped, or that the build tags leave out, fails it.
//
// LEVELS. A failing guard of a preview contract is reported and the build goes
// on; one of a stable contract fails the build. A stable contract with no guard
// is reported until FreezeRelease is set and fails the build from the freeze.
// An unknown level fails the build: it is neither promise.
//
// EXIT: 0 every surface guard and stable contract guard passed · 1 one failed,
// was skipped or is missing · 2 the gate could not run.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/publicsurface"
	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

// Outcome is what running one guard came to.
type Outcome int

const (
	// Passed: the guard ran and found no incompatible change.
	Passed Outcome = iota
	// Failed: the guard found an incompatible change or could not run.
	Failed
	// Skipped: the guard, or one of its tests, did not run.
	Skipped
)

func (o Outcome) String() string {
	switch o {
	case Passed:
		return "PASS"
	case Failed:
		return "FAIL"
	case Skipped:
		return "SKIP"
	default:
		return fmt.Sprintf("Outcome(%d)", int(o))
	}
}

// Result is one guard's outcome and what explains it.
type Result struct {
	Outcome Outcome
	// Detail explains a Failed or Skipped outcome: the guard's own output,
	// trimmed, or the test that did not run.
	Detail string
}

// Runner runs one guard.
type Runner interface {
	Run(ctx context.Context, g publicsurface.Guard) Result
}

// Table is what the gate checks.
type Table struct {
	Surfaces      []publicsurface.Surface
	Contracts     []publicsurface.Contract
	FreezeRelease string
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "verify-public-surface: working directory: %v\n", err)
		os.Exit(gate.ExitToolError)
	}
	table := Table{
		Surfaces:      publicsurface.Surfaces(),
		Contracts:     publicsurface.Contracts(),
		FreezeRelease: publicsurface.FreezeRelease,
	}
	os.Exit(run(context.Background(), table, ExecRunner{Root: root}, os.Stdout))
}

// run checks every entry of t with r and returns the gate's exit code.
func run(ctx context.Context, t Table, r Runner, out io.Writer) int {
	if len(t.Surfaces) == 0 {
		fmt.Fprintln(out, "verify-public-surface FAIL: the surface table is empty")
		return gate.ExitFindings
	}
	var findings []string

	for _, s := range t.Surfaces {
		subject := "surface " + s.Name
		if len(s.Guards) == 0 {
			findings = append(findings, subject+": no guard")
			fmt.Fprintf(out, "FAIL %s: no guard\n", subject)
			continue
		}
		for _, g := range s.Guards {
			res := r.Run(ctx, g)
			report(out, res, subject, g)
			if res.Outcome != Passed {
				findings = append(findings, fmt.Sprintf("%s: %s %s", subject, g.Name, res.Outcome))
			}
		}
	}

	for _, c := range t.Contracts {
		subject := fmt.Sprintf("contract %s (%s)", c.Name, c.Level)
		if !c.Level.Valid() {
			findings = append(findings, subject+": level is neither preview nor stable")
			fmt.Fprintf(out, "FAIL %s: level is neither preview nor stable\n", subject)
			continue
		}
		if len(c.Guards) == 0 {
			if c.Level == publicsurface.Stable && t.FreezeRelease != "" {
				findings = append(findings, subject+": no guard after the freeze")
				fmt.Fprintf(out, "FAIL %s: no guard after the freeze (%s)\n", subject, t.FreezeRelease)
			} else {
				fmt.Fprintf(out, "NOTE %s: no guard yet\n", subject)
			}
			continue
		}
		for _, g := range c.Guards {
			res := r.Run(ctx, g)
			if res.Outcome != Passed && c.Level == publicsurface.Preview {
				fmt.Fprintf(out, "REPORT %s: %s %s (preview: reported, not fatal)\n", subject, g.Name, res.Outcome)
				writeDetail(out, res.Detail)
				continue
			}
			report(out, res, subject, g)
			if res.Outcome != Passed {
				findings = append(findings, fmt.Sprintf("%s: %s %s", subject, g.Name, res.Outcome))
			}
		}
	}

	if len(findings) > 0 {
		fmt.Fprintf(out, "verify-public-surface FAIL: %d guard(s) did not pass:\n", len(findings))
		for _, f := range findings {
			fmt.Fprintf(out, "  %s\n", f)
		}
		return gate.ExitFindings
	}
	fmt.Fprintln(out, "verify-public-surface OK: every surface guard and stable contract guard passed")
	return gate.ExitClean
}

func report(out io.Writer, res Result, subject string, g publicsurface.Guard) {
	fmt.Fprintf(out, "%s %s: %s\n", res.Outcome, subject, g.Name)
	if res.Outcome != Passed {
		writeDetail(out, res.Detail)
	}
}

func writeDetail(out io.Writer, detail string) {
	for _, line := range strings.Split(strings.TrimRight(detail, "\n"), "\n") {
		if line != "" {
			fmt.Fprintf(out, "    %s\n", line)
		}
	}
}

// ExecRunner runs a guard in the repository at Root: a Makefile target with
// make, a test guard with go test -json.
type ExecRunner struct {
	Root string
	// Make and Go are the commands run; empty means "make" and "go".
	Make, Go string
}

// detailLines bounds the output a failing guard reports.
const detailLines = 40

// Run implements Runner.
func (e ExecRunner) Run(ctx context.Context, g publicsurface.Guard) Result {
	switch {
	case g.Make != "" && len(g.Tests) > 0:
		return Result{Outcome: Failed, Detail: "the guard names a Makefile target and tests"}
	case g.Make != "":
		return e.runMake(ctx, g)
	case len(g.Tests) > 0:
		return e.runTests(ctx, g)
	default:
		return Result{Outcome: Failed, Detail: "the guard names neither a Makefile target nor tests"}
	}
}

func (e ExecRunner) runMake(ctx context.Context, g publicsurface.Guard) Result {
	bin := e.Make
	if bin == "" {
		bin = "make"
	}
	args := append([]string{"--no-print-directory", g.Make}, g.Vars...)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = e.Root
	output, err := cmd.CombinedOutput()
	if err != nil {
		return Result{Outcome: Failed, Detail: fmt.Sprintf("make %s: %v\n%s", strings.Join(args[1:], " "), err, tail(output))}
	}
	return Result{Outcome: Passed}
}

// testEvent is the part of a go test -json event the gate reads.
type testEvent struct {
	Action string
	Test   string
	Output string
}

func (e ExecRunner) runTests(ctx context.Context, g publicsurface.Guard) Result {
	if g.Package == "" {
		return Result{Outcome: Failed, Detail: "the guard names tests and no package"}
	}
	bin := e.Go
	if bin == "" {
		bin = "go"
	}
	args := []string{"test", "-json", "-count=1"}
	if g.Tags != "" {
		args = append(args, "-tags", g.Tags)
	}
	args = append(args, "-run", "^("+strings.Join(g.Tests, "|")+")$", g.Package)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = e.Root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	outcomes, output, parseErr := parseTestEvents(stdout)
	if parseErr != nil {
		return Result{Outcome: Failed, Detail: fmt.Sprintf("go test %s: read its -json output: %v\n%s", g.Package, parseErr, tail(stderr.Bytes()))}
	}
	return judgeTests(g, outcomes, output, err, stderr.Bytes())
}

// parseTestEvents reads a go test -json stream: the last pass, fail or skip
// of each top-level test, and the stream's output text.
func parseTestEvents(stream []byte) (map[string]string, []byte, error) {
	outcomes := map[string]string{}
	var output bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(stream))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ev testEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			// go test writes build failures as plain text on stdout.
			output.Write(line)
			output.WriteByte('\n')
			continue
		}
		output.WriteString(ev.Output)
		if ev.Test == "" || strings.Contains(ev.Test, "/") {
			continue
		}
		switch ev.Action {
		case "pass", "fail", "skip":
			outcomes[ev.Test] = ev.Action
		}
	}
	if err := sc.Err(); err != nil {
		return nil, nil, err
	}
	return outcomes, output.Bytes(), nil
}

// judgeTests turns the outcomes of g's tests into the guard's result: every
// named test must have passed.
func judgeTests(g publicsurface.Guard, outcomes map[string]string, output []byte, runErr error, stderr []byte) Result {
	var failed, skipped []string
	for _, name := range g.Tests {
		switch outcomes[name] {
		case "pass":
		case "fail":
			failed = append(failed, name)
		case "skip":
			skipped = append(skipped, name+" was skipped")
		default:
			skipped = append(skipped, name+" did not run")
		}
	}
	switch {
	case len(failed) > 0:
		return Result{Outcome: Failed, Detail: "failed: " + strings.Join(failed, ", ") + "\n" + tail(output)}
	case len(skipped) > 0:
		detail := strings.Join(skipped, "; ")
		if runErr != nil {
			detail += fmt.Sprintf("\ngo test %s: %v\n%s%s", g.Package, runErr, tail(output), tail(stderr))
		}
		return Result{Outcome: Skipped, Detail: detail}
	case runErr != nil:
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			return Result{Outcome: Failed, Detail: fmt.Sprintf("go test %s: %v", g.Package, runErr)}
		}
		return Result{Outcome: Failed, Detail: fmt.Sprintf("go test %s: %v\n%s%s", g.Package, runErr, tail(output), tail(stderr))}
	}
	return Result{Outcome: Passed}
}

// tail is the last detailLines lines of b.
func tail(b []byte) string {
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > detailLines {
		lines = append([]string{"..."}, lines[len(lines)-detailLines:]...)
	}
	return strings.Join(lines, "\n") + "\n"
}
