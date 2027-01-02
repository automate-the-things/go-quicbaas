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

// Command verifycliflags diffs the `init` flag set of xkmsctl against quicbaas to
// catch operator-UX drift across the pair.
//
// The flag set is sourced from each binary's `init --help` output, which is the
// surface an operator actually meets. Long flag names are extracted and xkmsctl —
// the canonical reference — is compared against quicbaas. QuicBaaS may carry
// additional QuicBaaS-specific flags not present on xkmsctl, but must NOT be
// missing any xkmsctl flag; an xkmsctl flag quicbaas omits is drift.
//
// quicbaas init is a group of verbs, and some xkmsctl init flags are on the verb
// that uses them. verbFlags names those verbs; for each one the flags its own
// `init <verb> --help` DECLARES are read, and a flag it lost is drift.
//
// BOTH BINARIES ARE REQUIRED. The shell gate this replaces built each one with
// its errors discarded and exited 0 when either failed to build, so a compile
// error in xkmsctl read as a pass (go-quicbaas#942). A gate that cannot build its
// reference has not compared anything, and says so with a typed error naming the
// package that would not build.
//
// qrdbctl IS GONE, not dropped by accident: the shell gate built it, extracted
// its flag set into QRDB_FLAGS at verify-cli-flags.sh:50, and never read the
// variable again. It was a minute of build time spent on a comparison nobody
// made.
//
// EXIT: 0 no drift, or drift while advisory · 1 drift under -strict · 2 the gate
// could not run.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

// referencePackage is the canonical operator surface; subjectPackage is the one
// held against it.
const (
	referencePackage = "github.com/jeremyhahn/go-xkms/cmd/xkmsctl"
	subjectPackage   = "github.com/jeremyhahn/go-quicbaas/cmd/quicbaas"
	subcommand       = "init"
)

var (
	// longFlag matches a long flag name as it appears in help output.
	longFlag = regexp.MustCompile(`--[a-z][a-z0-9-]*`)
	// declaredFlag matches the line of a flag section that declares a flag, at
	// the indentation pflag gives it; a wrapped description is indented deeper.
	declaredFlag = regexp.MustCompile(`^(?:  -[A-Za-z0-9], |      )(--[a-z][a-z0-9-]*)`)
)

// verbFlag is an xkmsctl init flag that quicbaas has on verbs of its init
// group: each verb listed must declare it.
type verbFlag struct {
	reason string
	verbs  []string
}

// verbFlags are the xkmsctl init flags quicbaas carries on the verb that uses
// them. quicbaas init is a verb group against a running daemon
// (cmd/quicbaas/init.go): the group itself carries only --output, so
// `init --help` lists none of these and each verb's own help is read.
var verbFlags = map[string]verbFlag{
	"--server": {
		reason: "the address of the daemon, on the verbs that take one in place of --address",
		verbs: []string{"initialize", "status", "claim-cert", "claim-share", "enroll-external-officer",
			"officer register", "officer list", "officer status"},
	},
	"--spki-pin":  {reason: "checked when an officer claims a certificate", verbs: []string{"claim-cert"}},
	"--so-pin":    {reason: "the ceremony and CSR signing need the SO PIN", verbs: []string{"initialize", "sign-csr"}},
	"--user-pin":  {reason: "the ceremony sets the user PIN", verbs: []string{"initialize"}},
	"--threshold": {reason: "the M of the ceremony's M-of-N", verbs: []string{"initialize"}},
	"--hostname":  {reason: "the ceremony issues the serving certificate", verbs: []string{"initialize"}},
	"--sans":      {reason: "the ceremony issues the serving certificate", verbs: []string{"initialize"}},
}

// allowedDifferences are xkmsctl flags quicbaas does not have on init or on any
// verb of it, each with the reason. A flag quicbaas has on a verb belongs in
// verbFlags, which checks that the verb keeps it.
//
// The keys are flag NAMES, not secrets; gosec's G101 heuristic reads
// "--token" and "--pkcs11-pin" as credential material.
//
//nolint:gosec // G101: flag names, not credentials
var allowedDifferences = map[string]string{
	"--token":   "xkmsctl uses --token for legacy auth; quicbaas uses mTLS",
	"--verbose": "quicbaas uses --log-level",
	"--shares":  "quicbaas init initialize takes one --so per officer; the share count is the number of officers",

	// What xkmsctl init sets up locally is the running daemon's configuration
	// in quicbaas, which init drives and does not configure.
	"--backend":          "the key backend is the daemon's configuration, not an init flag",
	"--key-dir":          "the key directory is the daemon's configuration, not an init flag",
	"--pkcs11-module":    "the PKCS#11 backend is the daemon's configuration, not an init flag",
	"--pkcs11-pin":       "the PKCS#11 backend is the daemon's configuration, not an init flag",
	"--pkcs11-slot":      "the PKCS#11 backend is the daemon's configuration, not an init flag",
	"--barrier-strategy": "the barrier strategy is the daemon's configuration; init initialize takes M-of-N with --threshold",
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// BuildError reports that a binary the comparison needs would not build. The
// compiler's own output is carried, because "could not build" without it sends
// the reader back to reproduce what the gate already knows.
type BuildError struct {
	Package string
	Output  string
	Err     error
}

func (e *BuildError) Error() string {
	return "cannot build " + e.Package + ": " + e.Err.Error() + "\n" + e.Output
}

func (e *BuildError) Unwrap() error { return e.Err }

// EmptyFlagSetError reports that a binary's help output yielded no long flags.
// An empty reference set makes the comparison vacuously true, which is the shape
// of a gate that has stopped reading its input.
type EmptyFlagSetError struct {
	Package string
	// Verb is the init verb whose help was read; empty for init itself.
	Verb string
	// Output is what the binary printed, and Err why it stopped, if it did. A
	// CLI may legitimately answer --help non-zero, so neither is a failure on
	// its own -- but when the extraction is empty they are the only account of
	// what happened.
	Output string
	Err    error
}

func (e *EmptyFlagSetError) Error() string {
	command := e.Package + " " + subcommand
	if e.Verb != "" {
		command += " " + e.Verb
	}
	msg := "extracted no long flags from " + command + " --help"
	if e.Err != nil {
		msg += " (" + e.Err.Error() + ")"
	}
	if trimmed := strings.TrimSpace(e.Output); trimmed != "" {
		msg += ": " + trimmed
	}
	return msg
}

func (e *EmptyFlagSetError) Unwrap() error { return e.Err }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verifycliflags", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "repository root to build from")
	strict := fs.Bool("strict", false, "fail on drift instead of reporting it as advisory")
	if err := fs.Parse(args); err != nil {
		return gate.ExitToolError
	}

	work, err := os.MkdirTemp("", "verifycliflags-")
	if err != nil {
		fmt.Fprintln(stderr, "verify-cli-flags:", err)
		return gate.ExitToolError
	}
	defer func() {
		if rerr := os.RemoveAll(work); rerr != nil {
			fmt.Fprintln(stderr, "verify-cli-flags: cannot remove the workspace:", rerr)
		}
	}()

	reference, err := flagSetOf(*root, work, "xkmsctl", referencePackage)
	if err != nil {
		fmt.Fprintln(stderr, "verify-cli-flags FAIL:", err)
		return gate.ExitToolError
	}
	subject, err := flagSetOf(*root, work, "quicbaas", subjectPackage)
	if err != nil {
		fmt.Fprintln(stderr, "verify-cli-flags FAIL:", err)
		return gate.ExitToolError
	}

	verbs, err := verbFlagSets(filepath.Join(work, "quicbaas"), checkedVerbs())
	if err != nil {
		fmt.Fprintln(stderr, "verify-cli-flags FAIL:", err)
		return gate.ExitToolError
	}

	return decide(reference, subject, verbs, *strict, stdout)
}

// decide is the gate's verdict: every reference flag the subject omits, minus the
// documented differences, and every flag of verbFlags that a verb which must
// carry it does not declare. verbs holds the flags each init verb declares.
func decide(reference, subject []string, verbs map[string][]string, strict bool, stdout io.Writer) int {
	missing := append(drift(reference, subject), verbDrift(reference, verbs)...)
	if len(missing) == 0 {
		fmt.Fprintln(stdout, "verify-cli-flags OK: every xkmsctl init flag is present on quicbaas init or on the verb that uses it")
		return gate.ExitClean
	}

	if strict {
		fmt.Fprintln(stdout, "verify-cli-flags FAIL (-strict): quicbaas init missing xkmsctl init flags:")
		for _, name := range missing {
			fmt.Fprintln(stdout, "  "+name)
		}
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "Add the missing flags to cmd/quicbaas/init.go or, if intentionally")
		fmt.Fprintln(stdout, "absent, append to allowedDifferences in scripts/verifycliflags/main.go. A flag")
		fmt.Fprintln(stdout, "reported on a verb was on that verb and is gone.")
		return gate.ExitFindings
	}

	fmt.Fprintln(stdout, "verify-cli-flags WARN: quicbaas init missing xkmsctl init flags (advisory):")
	for _, name := range missing {
		fmt.Fprintln(stdout, "  "+name)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Several xkmsctl init flags are not yet on quicbaas init. The flag-set")
	fmt.Fprintln(stdout, "drift is tracked but not blocking — re-run with STRICT=1 to fail CI.")
	fmt.Fprintln(stdout, "Add the missing flags to cmd/quicbaas/init.go (preferred) or append")
	fmt.Fprintln(stdout, "allowedDifferences in scripts/verifycliflags/main.go (last resort).")
	return gate.ExitClean
}

// drift returns the reference flags the subject does not carry, excluding the
// documented differences, sorted.
func drift(reference, subject []string) []string {
	present := make(map[string]bool, len(subject))
	for _, name := range subject {
		present[name] = true
	}
	var missing []string
	for _, name := range reference {
		if present[name] {
			continue
		}
		if _, allowed := allowedDifferences[name]; allowed {
			continue
		}
		if _, onVerb := verbFlags[name]; onVerb {
			continue // verbDrift checks it
		}
		missing = append(missing, name)
	}
	sort.Strings(missing)
	return missing
}

// verbDrift returns, sorted, each reference flag of verbFlags that a verb which
// must carry it does not declare, with the verb. An entry the reference no
// longer has is not checked.
func verbDrift(reference []string, verbs map[string][]string) []string {
	var missing []string
	for _, name := range reference {
		for _, verb := range verbFlags[name].verbs {
			if !slices.Contains(verbs[verb], name) {
				missing = append(missing, name+" on quicbaas "+subcommand+" "+verb)
			}
		}
	}
	sort.Strings(missing)
	return missing
}

// checkedVerbs are the init verbs verbFlags names, sorted.
func checkedVerbs() []string {
	var verbs []string
	for _, f := range verbFlags {
		verbs = append(verbs, f.verbs...)
	}
	slices.Sort(verbs)
	return slices.Compact(verbs)
}

// verbFlagSets returns the flags the help of each init verb of binary declares.
// A verb whose help declares none was not read, and is an error.
func verbFlagSets(binary string, verbs []string) (map[string][]string, error) {
	out := make(map[string][]string, len(verbs))
	for _, verb := range verbs {
		args := append(append([]string{subcommand}, strings.Fields(verb)...), "--help")
		text, err := exec.Command(binary, args...).CombinedOutput()
		flags := declaredFlags(string(text))
		if len(flags) == 0 {
			return nil, &EmptyFlagSetError{Package: filepath.Base(binary), Verb: verb, Output: string(text), Err: err}
		}
		out[verb] = flags
	}
	return out, nil
}

// declaredFlags returns the sorted long flags that the flag sections of a help
// text declare. A flag that prose, an example or a description mentions is not
// one the command takes.
func declaredFlags(help string) []string {
	var out []string
	inSection := false
	for _, line := range strings.Split(help, "\n") {
		switch {
		case line == "Flags:" || line == "Global Flags:":
			inSection = true
		case strings.TrimSpace(line) == "":
			inSection = false
		case inSection:
			if m := declaredFlag.FindStringSubmatch(line); m != nil {
				out = append(out, m[1])
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// flagSetOf builds the package and returns the long flags its subcommand's help
// output advertises.
func flagSetOf(root, work, name, pkg string) ([]string, error) {
	binary := filepath.Join(work, name)
	build := exec.Command("go", "build", "-o", binary, pkg)
	build.Dir = root
	output, err := build.CombinedOutput()
	if err != nil {
		return nil, &BuildError{Package: pkg, Output: string(output), Err: err}
	}

	help := exec.Command(binary, subcommand, "--help")
	help.Dir = root
	// A CLI may answer --help with a non-zero status, so the status is not the
	// signal -- the text is. But if the text yields nothing, WHY the invocation
	// failed is the only thing that will tell the reader what happened, so it is
	// carried into the error rather than discarded.
	text, runErr := help.CombinedOutput()
	flags := extractFlags(string(text))
	if len(flags) == 0 {
		return nil, &EmptyFlagSetError{Package: pkg, Output: string(text), Err: runErr}
	}
	return flags, nil
}

// extractFlags returns the unique, sorted long flag names mentioned in help text.
func extractFlags(text string) []string {
	found := longFlag.FindAllString(text, -1)
	sort.Strings(found)
	out := found[:0]
	for i, name := range found {
		if i == 0 || found[i-1] != name {
			out = append(out, name)
		}
	}
	return out
}
