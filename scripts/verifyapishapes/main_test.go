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
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

// writeQRDB writes a stand-in for the go-qrdb sdk/go module root, carrying the
// two files the canonical names are declared in.
func writeQRDB(t *testing.T, barrier, ceremony string) string {
	t.Helper()
	dir := t.TempDir()
	transport := filepath.Join(dir, "transport")
	if err := os.MkdirAll(transport, 0o755); err != nil {
		t.Fatalf("creating the fixture transport directory: %v", err)
	}
	for name, content := range map[string]string{
		"barrier_types.go":  "package transport\n\n" + barrier,
		"ceremony_types.go": "package transport\n\n" + ceremony,
	} {
		if err := os.WriteFile(filepath.Join(transport, name), []byte(content), 0o644); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}
	return dir
}

// writeTS writes a stand-in TypeScript types file.
func writeTS(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "types.ts")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing the fixture types.ts: %v", err)
	}
	return path
}

func TestRunPassesWhenEveryGoTypeIsMirrored(t *testing.T) {
	qrdb := writeQRDB(t,
		"type BarrierStatusResponse struct{}\n"+
			"type BarrierUnsealRequest struct{}\n"+
			// The verbose upstream spelling normalizes onto the TS SDK's.
			"type BarrierInitializeShamirRequest struct{}\n"+
			"type BootstrapBundleRequest struct{}\n",
		// go-qrdb declares this without the Ceremony prefix the TS SDK gives it.
		"type EnrollExternalOfficerRequest struct{}\n"+
			"type CeremonyStatusResponse struct{}\n")
	ts := writeTS(t,
		"export interface BarrierStatusResponse {}\n"+
			"export interface BarrierUnsealRequest {}\n"+
			"export interface BarrierShamirInitRequest {}\n"+
			"export type BarrierShamirRequest = unknown;\n"+
			"export interface BootstrapBundleRequest {}\n"+
			"export interface CeremonyEnrollExternalOfficerRequest {}\n"+
			"export interface CeremonyStatusResponse {}\n"+
			// A local convenience alias: the TS surface may be a strict superset.
			"export interface BarrierLocalConvenience {}\n")

	var stdout, stderr strings.Builder
	status := run([]string{"-qrdb-dir", qrdb, "-ts-types", ts}, &stdout, &stderr)
	if status != gate.ExitClean {
		t.Fatalf("run exited %d, want %d\nstdout: %s\nstderr: %s",
			status, gate.ExitClean, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "every Go barrier/ceremony/bootstrap type is mirrored") {
		t.Fatalf("the pass was not reported: %q", stdout.String())
	}
}

func TestRunFailsOnAGoTypeWithNoTypeScriptCounterpart(t *testing.T) {
	// THE CASE THAT MATTERS. This is the drift class the gate exists for: a type
	// added or renamed upstream that the downstream SDK does not know about.
	qrdb := writeQRDB(t,
		"type BarrierStatusResponse struct{}\n"+
			"type BarrierBrandNewVerbRequest struct{}\n",
		"type CeremonyStatusResponse struct{}\n")
	ts := writeTS(t,
		"export interface BarrierStatusResponse {}\n"+
			"export interface CeremonyStatusResponse {}\n")

	var stdout, stderr strings.Builder
	status := run([]string{"-qrdb-dir", qrdb, "-ts-types", ts}, &stdout, &stderr)
	if status != gate.ExitFindings {
		t.Fatalf("run exited %d, want %d\nstdout: %s", status, gate.ExitFindings, stdout.String())
	}
	report := stdout.String()
	if !strings.Contains(report, "Go types missing from TypeScript SDK") {
		t.Fatalf("the failure was not reported: %s", report)
	}
	if !strings.Contains(report, "BarrierBrandNewVerbRequest") {
		t.Fatalf("the report does not name the drifted type: %s", report)
	}
	if strings.Contains(report, "BarrierStatusResponse") {
		t.Fatalf("the report names a type that IS mirrored: %s", report)
	}
}

func TestRunHonoursTheTrackedExemptions(t *testing.T) {
	// knownUnmirrored is not a way to make the gate unable to fail: the entry
	// must be exact, a neighbouring name still fails, and a name whose drift
	// was closed fails again when the TS mirror goes missing.
	qrdb := writeQRDB(t,
		"type BarrierStatusResponse struct{}\n"+
			"type BarrierSealRequest struct{}\n"+
			"type BarrierEnableEncryptionRequest struct{}\n",
		"type CeremonyStatusResponse struct{}\n"+
			"type CeremonyOfficer struct{}\n"+
			"type CeremonyOfficerList struct{}\n")
	ts := writeTS(t,
		"export interface BarrierStatusResponse {}\n"+
			"export interface CeremonyStatusResponse {}\n")

	var stdout, stderr strings.Builder
	status := run([]string{"-qrdb-dir", qrdb, "-ts-types", ts}, &stdout, &stderr)
	if status != gate.ExitFindings {
		t.Fatalf("run exited %d, want %d\nstdout: %s", status, gate.ExitFindings, stdout.String())
	}
	report := stdout.String()
	// BarrierSealRequest was exempt until go-quicbaas#946 closed its drift.
	for _, closed := range []string{"BarrierSealRequest", "BarrierEnableEncryptionRequest", "CeremonyOfficerList"} {
		if !strings.Contains(report, closed) {
			t.Fatalf("%s is not exempt, so its missing TS mirror must be reported: %s", closed, report)
		}
	}
	if strings.Contains(report, "CeremonyOfficer\n") {
		t.Fatalf("CeremonyOfficer is on the exemption list and must not be reported: %s", report)
	}
}

func TestRunRefusesToCompareNothing(t *testing.T) {
	// Every one of these used to be a silent `exit 0`. An input the gate cannot
	// read is a tool error naming what is missing — never a pass.
	good := "type BarrierStatusResponse struct{}\n"
	cases := []struct {
		name string
		args func(t *testing.T) []string
	}{
		{
			name: "the canonical Go files are absent",
			args: func(t *testing.T) []string {
				return []string{"-qrdb-dir", t.TempDir(), "-ts-types", writeTS(t, "export interface BarrierStatusResponse {}\n")}
			},
		},
		{
			name: "the TypeScript file is absent",
			args: func(t *testing.T) []string {
				return []string{"-qrdb-dir", writeQRDB(t, good, ""), "-ts-types", filepath.Join(t.TempDir(), "nonesuch.ts")}
			},
		},
		{
			name: "the Go extraction matched nothing",
			args: func(t *testing.T) []string {
				return []string{"-qrdb-dir", writeQRDB(t, "type Unrelated struct{}\n", ""),
					"-ts-types", writeTS(t, "export interface BarrierStatusResponse {}\n")}
			},
		},
		{
			name: "the TypeScript extraction matched nothing",
			args: func(t *testing.T) []string {
				return []string{"-qrdb-dir", writeQRDB(t, good, ""), "-ts-types", writeTS(t, "export interface Unrelated {}\n")}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if status := run(tc.args(t), &stdout, &stderr); status != gate.ExitToolError {
				t.Fatalf("run exited %d, want %d (a skip is not an answer)\nstdout: %s\nstderr: %s",
					status, gate.ExitToolError, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), "FAIL") {
				t.Fatalf("the failure was not reported: %q", stderr.String())
			}
		})
	}
}

func TestRunRejectsAnUnknownFlag(t *testing.T) {
	var stdout, stderr strings.Builder
	if status := run([]string{"-nonesuch"}, &stdout, &stderr); status != gate.ExitToolError {
		t.Fatalf("run exited %d, want %d", status, gate.ExitToolError)
	}
}

func TestRunComparesTheFields(t *testing.T) {
	// One pair, every kind of type it can carry. Each case replaces one piece
	// of the matching pair and states the finding it must give.
	const (
		goResponse = `import "time"

type Base struct {
	Kind string ` + "`json:\"kind\"`" + `
}

type BarrierMode string

type BarrierItem struct {
	ID string ` + "`json:\"id\"`" + `
}

type BarrierStatusResponse struct {
	Base
	State   string            ` + "`json:\"state\"`" + `
	Mode    BarrierMode       ` + "`json:\"mode\"`" + `
	Seal    []byte            ` + "`json:\"seal,omitempty\"`" + `
	At      *time.Time        ` + "`json:\"at,omitempty\"`" + `
	Ready   bool              ` + "`json:\"ready\"`" + `
	Count   uint32            ` + "`json:\"count\"`" + `
	Shares  [][]byte          ` + "`json:\"shares\"`" + `
	Labels  map[string]string ` + "`json:\"labels\"`" + `
	Items   []BarrierItem     ` + "`json:\"items\"`" + `
	Skipped string            ` + "`json:\"-\"`" + `
	private string
}
`
		tsResponse = `
/* export interface BarrierCommented { } */
export type BarrierMode = 'auto' | 'manual'; // one of two: {
export interface BarrierItem { id: string }
export interface BarrierStatusResponse {
  /** The kind; not a field: string. */
  kind: string;
  state: string;
  mode: BarrierMode;
  seal?: string;
  at?: string;
  ready: boolean;
  count: number;
  shares: string[];
  labels: Record<string, string>;
  items: BarrierItem[];
}
`
	)
	goRequest := "type CeremonyRunRequest struct {\n\tPin string `json:\"pin\"`\n\tHost string `json:\"host,omitempty\"`\n}\n"
	tsRequest := "export interface CeremonyRunRequest { pin: string; host?: string }\n"
	cases := []struct {
		name   string
		inGo   bool
		old    string
		new    string
		status int
		want   string
	}{
		{name: "the sides match", status: gate.ExitClean, want: "field by field"},
		{name: "a field removed from TypeScript", old: "  state: string;\n",
			status: gate.ExitFindings, want: "BarrierStatusResponse.state: only in Go"},
		{name: "an embedded field removed from TypeScript", old: "  kind: string;\n",
			status: gate.ExitFindings, want: "BarrierStatusResponse.kind: only in Go"},
		{name: "a field added to TypeScript", old: "  ready: boolean;\n", new: "  ready: boolean;\n  extra?: string;\n",
			status: gate.ExitFindings, want: "BarrierStatusResponse.extra: only in TypeScript"},
		{name: "a field Go does not send", old: "  ready: boolean;\n", new: "  ready: boolean;\n  Skipped: string;\n",
			status: gate.ExitFindings, want: "BarrierStatusResponse.Skipped: only in TypeScript"},
		{name: "another type", old: "count: number", new: "count: string",
			status: gate.ExitFindings, want: "BarrierStatusResponse.count: Go has number, TypeScript has string"},
		{name: "a list that became one", old: "shares: string[]", new: "shares: string",
			status: gate.ExitFindings, want: "BarrierStatusResponse.shares: Go has string[], TypeScript has string"},
		{name: "another value type of a map", old: "Record<string, string>", new: "Record<string, number>",
			status: gate.ExitFindings, want: "BarrierStatusResponse.labels: Go has Record<string, string>, TypeScript has Record<string, number>"},
		{name: "another struct", old: "items: BarrierItem[]", new: "items: BarrierStatusResponse[]",
			status: gate.ExitFindings, want: "BarrierStatusResponse.items: Go has BarrierItem[], TypeScript has BarrierStatusResponse[]"},
		{name: "an inline object", old: "items: BarrierItem[]", new: "items: { id: { a: string } }[]",
			status: gate.ExitFindings, want: "BarrierStatusResponse.items: Go has BarrierItem[], TypeScript has an inline object[]"},
		{name: "a response field Go may leave out", old: "seal?: string", new: "seal: string",
			status: gate.ExitFindings, want: "BarrierStatusResponse.seal: Go may leave it out, TypeScript requires it"},
		{name: "a response field Go always sends", old: "state: string", new: "state?: string",
			status: gate.ExitFindings, want: "BarrierStatusResponse.state: Go always sends it, TypeScript has it optional"},
		{name: "a named string that became a number", old: "'auto' | 'manual'", new: "number",
			status: gate.ExitFindings, want: "BarrierMode: Go has string, TypeScript has number"},
		{name: "a request field is free to be optional", old: "pin: string", new: "pin?: string",
			status: gate.ExitClean, want: "field by field"},
		{name: "an interface that became unknown", old: "export interface BarrierItem { id: string }", new: "export type BarrierItem = unknown;",
			status: gate.ExitFindings, want: "BarrierItem.id: only in Go"},
		{name: "a field Go adds", inGo: true, old: "\tprivate string\n", new: "\tAdded int\n",
			status: gate.ExitFindings, want: "BarrierStatusResponse.Added: only in Go"},
		{name: "a pointer Go sends as null", inGo: true, old: "at,omitempty", new: "at",
			status: gate.ExitFindings, want: "BarrierStatusResponse.at: Go has string | null, TypeScript has string"},

		{name: "a Go type of another package", inGo: true, old: "Count   uint32", new: "Count   big.Int",
			status: gate.ExitToolError, want: "Go field BarrierStatusResponse.count"},
		{name: "a map without string keys", inGo: true, old: "map[string]string", new: "map[int]string",
			status: gate.ExitToolError, want: "a map with number keys"},
		{name: "Go that does not parse", inGo: true, old: "type Base struct {", new: "type Base struct",
			status: gate.ExitToolError, want: "barrier_types.go"},
		{name: "a TypeScript type the file does not declare", old: "count: number", new: "count: Elsewhere",
			status: gate.ExitToolError, want: "\"Elsewhere\" is not declared"},
		{name: "a union of two types", old: "count: number", new: "count: number | string",
			status: gate.ExitToolError, want: "a union of number and string"},
		{name: "an intersection", old: "count: number", new: "count: number & string",
			status: gate.ExitToolError, want: "the type goes on with"},
		{name: "a method", old: "count: number", new: "count(): number",
			status: gate.ExitToolError, want: "belongs"},
		{name: "an index signature", old: "count: number", new: "[key: string]: number",
			status: gate.ExitToolError, want: "a member that is no field"},
		{name: "a comment that does not end", old: "/** The kind; not a field: string. */", new: "/** The kind",
			status: gate.ExitToolError, want: "a comment that does not end"},
		{name: "a brace that is never closed", old: "{ id: string }", new: "{ id: string",
			status: gate.ExitToolError, want: "never closed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goSide, tsSide := goResponse, tsResponse+tsRequest
			changed := &tsSide
			if tc.inGo {
				changed = &goSide
			}
			if !strings.Contains(*changed, tc.old) {
				t.Fatalf("the fixture has no %q", tc.old)
			}
			*changed = strings.Replace(*changed, tc.old, tc.new, 1)

			var stdout, stderr strings.Builder
			status := run([]string{"-qrdb-dir", writeQRDB(t, goSide, goRequest), "-ts-types", writeTS(t, tsSide)}, &stdout, &stderr)
			if status != tc.status {
				t.Fatalf("run exited %d, want %d\nstdout: %s\nstderr: %s", status, tc.status, stdout.String(), stderr.String())
			}
			if report := stdout.String() + stderr.String(); !strings.Contains(report, tc.want) {
				t.Fatalf("the report lacks %q: %s", tc.want, report)
			}
		})
	}
}

func TestNormalizeCollapsesConventionAndNotMeaning(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "BarrierInitializeShamirRequest", want: "BarrierShamirRequest"},
		{in: "BarrierInitializeShamirResponse", want: "BarrierShamirResponse"},
		{in: "CeremonyOfficerRequest", want: "CeremonyOfficer"},
		// Untouched: these are names, not conventions.
		{in: "BarrierStatusResponse", want: "BarrierStatusResponse"},
		{in: "BarrierSealRequest", want: "BarrierSealRequest"},
		{in: "BootstrapBundleResponse", want: "BootstrapBundleResponse"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			if got := normalize(tc.in); got != tc.want {
				t.Fatalf("normalize(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRewriteGoPrefixGivesTheDownstreamPrefix(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "EnrollExternalOfficerRequest", want: "CeremonyEnrollExternalOfficerRequest"},
		{in: "EnrollExternalOfficerResponse", want: "CeremonyEnrollExternalOfficerResponse"},
		{in: "BarrierStatusResponse", want: "BarrierStatusResponse"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			if got := rewriteGoPrefix(tc.in); got != tc.want {
				t.Fatalf("rewriteGoPrefix(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestEveryExemptionCarriesAReason(t *testing.T) {
	// Each entry is a name nobody is checking. An empty reason is how a list
	// like this stops being reviewable.
	for name, reason := range knownUnmirrored {
		if strings.TrimSpace(reason) == "" {
			t.Fatalf("%s is exempted with no reason", name)
		}
	}
}

func TestEveryMeantDifferenceIsExact(t *testing.T) {
	// An entry names one field, states the difference it excuses and why; any
	// other difference on that field is still a finding.
	const pair = "type BarrierUnsealRequest struct {\n\tSecret []byte `json:\"secret\"`\n}\n"
	for of, meant := range meantDifferences {
		if of.goType == "" || of.field == "" || meant.difference == "" || strings.TrimSpace(meant.reason) == "" {
			t.Errorf("%+v is not complete: %+v", of, meant)
		}
	}
	for ts, want := range map[string]int{
		"secret: Uint8Array": gate.ExitClean,
		"secret: number":     gate.ExitFindings,
		"":                   gate.ExitFindings,
		"secret: Uint8Array; passphrase: Uint8Array": gate.ExitFindings,
	} {
		var stdout, stderr strings.Builder
		got := run([]string{"-qrdb-dir", writeQRDB(t, pair, ""),
			"-ts-types", writeTS(t, "export interface BarrierUnsealRequest { "+ts+" }\n")}, &stdout, &stderr)
		if got != want {
			t.Errorf("with %q run exited %d, want %d\nstdout: %s\nstderr: %s", ts, got, want, stdout.String(), stderr.String())
		}
	}
}

func TestResolveModuleDirReportsWhatTheGoToolSaid(t *testing.T) {
	// The lab path this replaces produced a directory that did not exist and a
	// status of 0; the failure now carries the go tool's own complaint.
	_, err := resolveModuleDir(".", "example.invalid/not/a/dependency")
	var resolve *ModuleResolveError
	if !errors.As(err, &resolve) {
		t.Fatalf("resolveModuleDir = %v, want *ModuleResolveError", err)
	}
	if resolve.Unwrap() == nil {
		t.Fatal("ModuleResolveError must carry the underlying failure")
	}
	if !strings.Contains(resolve.Error(), "example.invalid/not/a/dependency") {
		t.Fatalf("the error does not name the module: %s", resolve.Error())
	}
	if !strings.Contains(resolve.Error(), "is it in go.mod") {
		t.Fatalf("the error does not say what to check: %s", resolve.Error())
	}
	if strings.TrimSpace(resolve.Output) == "" {
		t.Fatalf("the error does not carry the go tool's complaint: %+v", resolve)
	}
}

func TestTheDefaultInputsResolveToRealFiles(t *testing.T) {
	// This is what replaces the lab mount point, and it is the half of the gate
	// that used to be silently unsatisfiable. Whether the TypeScript surface
	// currently mirrors go-qrdb is `make verify-api-shapes`'s question, not this
	// suite's — asserting it here would make `make test` fail for a product
	// drift. What is asserted is that both inputs are REACHABLE by default.
	const repoRoot = "../.."

	dir, err := resolveModuleDir(repoRoot, qrdbSDKModule)
	if err != nil {
		t.Fatalf("resolving %s from the module graph: %v", qrdbSDKModule, err)
	}
	names, err := goTypes(dir)
	if err != nil {
		t.Fatalf("reading the canonical Go types from %s: %v", dir, err)
	}
	if len(names) == 0 {
		t.Fatal("the canonical Go type set is empty")
	}

	tsNames, err := tsTypesFrom(filepath.Join(repoRoot, defaultTSTypes))
	if err != nil {
		t.Fatalf("reading the default TypeScript surface: %v", err)
	}
	if len(tsNames) == 0 {
		t.Fatal("the TypeScript type set is empty")
	}
}

func TestEmptyTypeSetErrorNamesTheSideAndTheSource(t *testing.T) {
	err := &EmptyTypeSetError{Side: "Go", Source: "/mod"}
	for _, want := range []string{"Go", "/mod", "stopped matching"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the error omits %q: %s", want, err.Error())
		}
	}
}
