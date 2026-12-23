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
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// repoMakeDryRunVars is repoMakeDryRun with extra make arguments (variable
// assignments such as TEST_CPU_BUDGET=16, or -o <target>) appended.
func repoMakeDryRunVars(t *testing.T, target string, vars ...string) string {
	t.Helper()
	args := append([]string{"-n", "--no-print-directory", "-C", repoRoot, target}, vars...)
	cmd := exec.Command("make", args...)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %s %v: %v\n%s", target, vars, err, out)
	}
	return string(out)
}

// A job's CPU budget is split across the test binaries go test -p runs at
// once: each binary gets budget/p CPUs for GOMAXPROCS and -parallel, so the
// job as a whole stays within its cgroup quota.
func TestCoverageShardSplitsTheCPUBudget(t *testing.T) {
	out := repoMakeDryRunVars(t, "coverage-shard", "TEST_CPU_BUDGET=16", "TEST_P=2")
	for _, want := range []string{"GOMAXPROCS=8", "-p 2", "-parallel 8"} {
		if !strings.Contains(out, want) {
			t.Errorf("make -n coverage-shard TEST_CPU_BUDGET=16 lacks %q:\n%s", want, out)
		}
	}
}

func TestCPUBudgetNeverDropsBelowOne(t *testing.T) {
	out := repoMakeDryRunVars(t, "coverage-shard", "TEST_CPU_BUDGET=1", "TEST_P=2")
	for _, want := range []string{"GOMAXPROCS=1", "-p 1 -parallel 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("make -n coverage-shard TEST_CPU_BUDGET=1 lacks %q:\n%s", want, out)
		}
	}
}

func TestEveryCITestTargetCarriesTheSplit(t *testing.T) {
	tagChecks := []string{"check-insecure-tls", "check-build-tags", "check-local-keygen"}
	targets := map[string][]string{
		"coverage-shard":               nil,
		"test-sdk-go":                  nil,
		"test-minimal":                 tagChecks,
		"test-standard":                tagChecks,
		"test-lean":                    tagChecks,
		"test-awskms":                  {"check-build-tags"},
		"test-tooling":                 nil,
		"test-software-factory-worker": nil,
		"unit-pass-minimal":            nil,
		"unit-pass-standard":           nil,
		"unit-pass-lean":               nil,
	}
	for target, prereqs := range targets {
		t.Run(target, func(t *testing.T) {
			args := []string{"TEST_CPU_BUDGET=16", "TEST_P=2"}
			for _, p := range prereqs {
				args = append(args, "-o", p)
			}
			out := repoMakeDryRunVars(t, target, args...)
			found := 0
			for _, line := range strings.Split(out, "\n") {
				if !strings.Contains(line, "go test ") {
					continue
				}
				found++
				for _, want := range []string{"GOMAXPROCS=8", "-parallel 8"} {
					if !strings.Contains(line, want) {
						t.Errorf("%s: go test line lacks %q: %s", target, want, line)
					}
				}
			}
			if found == 0 {
				t.Errorf("%s: no go test line in make -n output:\n%s", target, out)
			}
		})
	}
}

// makePrint runs `make -s print-<variable>` in the repository with exactly
// env plus GOPROXY=off, and returns the trimmed output.
func makePrint(t *testing.T, env []string, variable string, vars ...string) string {
	t.Helper()
	args := append([]string{"-s", "--no-print-directory", "-C", repoRoot, "print-" + variable}, vars...)
	cmd := exec.Command("make", args...)
	cmd.Env = cleanMakeEnv(env...)
	// Read stdout only: make may warn on stderr (for example when whoami
	// finds no passwd entry), and that text is not part of the value.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("make -s print-%s %v (env %v): %v\nstdout:\n%s\nstderr:\n%s", variable, vars, env, err, out, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// cleanMakeEnv is the process environment without the names that steer the
// CPU budget (GOMAXPROCS, TEST_CPU_BUDGET, TEST_P, TEST_CPU_MAX_FILE) or
// that carry a calling make's command-line variables into a nested make
// (MAKEFLAGS, MFLAGS, MAKELEVEL), plus GOPROXY=off and extra.
// strippedMakeEnv is the process environment without the names that steer
// the CPU budget (GOMAXPROCS, TEST_CPU_BUDGET, TEST_P, TEST_CPU_MAX_FILE) or
// that carry a calling make's command-line variables into a nested make
// (MAKEFLAGS, MFLAGS, GNUMAKEFLAGS, MAKELEVEL), plus extra. It keeps the
// caller's module proxy: use it for a make or command that runs go list.
func strippedMakeEnv(extra ...string) []string {
	strip := []string{"GOMAXPROCS=", "TEST_CPU_BUDGET=", "TEST_P=", "TEST_CPU_MAX_FILE=", "MAKEFLAGS=", "MFLAGS=", "GNUMAKEFLAGS=", "MAKELEVEL="}
	var cmdEnv []string
	for _, kv := range os.Environ() {
		keep := true
		for _, prefix := range strip {
			if strings.HasPrefix(kv, prefix) {
				keep = false
				break
			}
		}
		if keep {
			cmdEnv = append(cmdEnv, kv)
		}
	}
	return append(cmdEnv, extra...)
}

// cleanMakeEnv is strippedMakeEnv plus GOPROXY=off and extra: use it for a
// make that only parses the Makefile or prints a value, never for one that
// runs go list.
func cleanMakeEnv(extra ...string) []string {
	return strippedMakeEnv(append([]string{"GOPROXY=off"}, extra...)...)
}

// TestStrippedMakeEnvKeepsTheModuleProxy checks that strippedMakeEnv keeps the
// caller's GOPROXY and drops a calling make's variables, and that
// cleanMakeEnv still turns the proxy off.
func TestStrippedMakeEnvKeepsTheModuleProxy(t *testing.T) {
	const proxy = "GOPROXY=https://proxy.example.invalid"
	t.Setenv("GOPROXY", "https://proxy.example.invalid")
	t.Setenv("MAKEFLAGS", " -- SHARD=1 SHARDS=2")
	t.Setenv("MAKELEVEL", "1")
	env := strippedMakeEnv("GOWORK=off")
	if !slices.Contains(env, proxy) {
		t.Errorf("strippedMakeEnv lacks %s", proxy)
	}
	if slices.Contains(env, "GOPROXY=off") {
		t.Error("strippedMakeEnv contains GOPROXY=off")
	}
	for _, kv := range env {
		for _, prefix := range []string{"MAKEFLAGS=", "MFLAGS=", "GNUMAKEFLAGS=", "MAKELEVEL="} {
			if strings.HasPrefix(kv, prefix) {
				t.Errorf("strippedMakeEnv keeps %s", kv)
			}
		}
	}
	if len(env) == 0 || env[len(env)-1] != "GOWORK=off" {
		t.Error("strippedMakeEnv does not end with GOWORK=off")
	}
	last := ""
	for _, kv := range cleanMakeEnv() {
		if strings.HasPrefix(kv, "GOPROXY=") {
			last = kv
		}
	}
	if last != "GOPROXY=off" {
		t.Errorf("cleanMakeEnv's last GOPROXY entry is %q, want GOPROXY=off", last)
	}
}

// TestCPUBudgetDerivation pins how the Makefile derives the test CPU budget:
// the budget is the cgroup v2 cpu.max quota rounded up, else GOMAXPROCS, else
// nproc, and each test binary gets budget/TEST_P CPUs, never fewer than 1.
func TestCPUBudgetDerivation(t *testing.T) {
	nprocOut, err := exec.Command("nproc").Output()
	if err != nil {
		t.Fatalf("nproc: %v", err)
	}
	nprocStr := strings.TrimSpace(string(nprocOut))
	nproc, err := strconv.Atoi(nprocStr)
	if err != nil {
		t.Fatalf("nproc printed %q: %v", nprocStr, err)
	}
	nprocJobs := 2
	if nproc < nprocJobs {
		nprocJobs = nproc
	}
	if nprocJobs < 1 {
		nprocJobs = 1
	}
	nprocBin := nproc / nprocJobs
	if nprocBin < 1 {
		nprocBin = 1
	}

	cases := []struct {
		name       string
		cpuMax     string
		env        []string
		testP      string
		wantBudget string
		wantJobs   string
		wantBin    string
	}{
		{"16-CPU quota", "1600000 100000\n", nil, "", "16", "2", "8"},
		{"fractional quota rounds up", "150000 100000\n", nil, "", "2", "2", "1"},
		{"half a CPU", "50000 100000\n", nil, "", "1", "1", "1"},
		{"4 binaries", "1600000 100000\n", nil, "4", "16", "4", "4"},
		{"1-CPU quota with TEST_P=4", "100000 100000\n", nil, "4", "1", "1", "1"},
		{"3 CPUs with TEST_P=4", "300000 100000\n", nil, "4", "3", "3", "1"},
		{"no quota uses GOMAXPROCS", "max 100000\n", []string{"GOMAXPROCS=6"}, "", "6", "2", "3"},
		{"no file uses GOMAXPROCS", "", []string{"GOMAXPROCS=5"}, "", "5", "2", "2"},
		{"no file and no GOMAXPROCS uses nproc", "", nil, "", nprocStr, strconv.Itoa(nprocJobs), strconv.Itoa(nprocBin)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cpu.max")
			if tc.cpuMax != "" {
				if err := os.WriteFile(path, []byte(tc.cpuMax), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			vars := []string{"TEST_CPU_MAX_FILE=" + path}
			if tc.testP != "" {
				vars = append(vars, "TEST_P="+tc.testP)
			}
			if got := makePrint(t, tc.env, "TEST_CPU_BUDGET", vars...); got != tc.wantBudget {
				t.Errorf("TEST_CPU_BUDGET = %q, want %q", got, tc.wantBudget)
			}
			if got := makePrint(t, tc.env, "TEST_JOBS", vars...); got != tc.wantJobs {
				t.Errorf("TEST_JOBS = %q, want %q", got, tc.wantJobs)
			}
			if got := makePrint(t, tc.env, "TEST_BIN_CPUS", vars...); got != tc.wantBin {
				t.Errorf("TEST_BIN_CPUS = %q, want %q", got, tc.wantBin)
			}
		})
	}
}
