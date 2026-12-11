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

package softwarefactoryworker

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These tests run the repository Makefile's build-worker-image target with
// DOCKER pointed at this test binary (TestMain, push_target_test.go), which
// records what it was asked and, for a "docker build" call, the value of each
// of the two DEVCACHE_* variables in ITS OWN process environment -- the
// only place a `--secret id=...,env=NAME` reads its value from, and so the
// only way to prove the Makefile's `export` actually carries a value through
// rather than merely naming the flag (go-quicbaas#1159, #3168).

// runBuildTarget runs `make build-worker-image` against the fake DOCKER, with
// the host's own DEVCACHE_* stripped first so a value the environment already
// carries (this fleet sets some for apt/docker's own mirror) cannot stand in
// for what the test passes.
func runBuildTarget(t *testing.T, env ...string) pushRun {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "calls")
	cmd := exec.CommandContext(t.Context(), "make", "--no-print-directory", "-C", root, "build-worker-image",
		"DOCKER="+self+" docker")
	base := environWithoutAny("DEVCACHE_GOPROXY", "DEVCACHE_NPM_REGISTRY")
	cmd.Env = append(base, append([]string{fakeToolEnv + "=1", fakeLogEnv + "=" + logPath}, env...)...)
	out, err := cmd.CombinedOutput()
	run := pushRun{output: string(out), err: err}
	if raw, readErr := os.ReadFile(logPath); readErr == nil {
		run.calls = strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
	return run
}

// devcacheEnvValue finds the fake docker's "ENV NAME=value" line for name and
// returns its value; a variable make never exported at all (impossible today,
// since the Makefile unconditionally `export`s both) and one exported
// empty are indistinguishable here on purpose -- GNU Make's bare `export VAR`
// always places VAR in the recipe's environment, empty when VAR has no
// value, and the Makefile's `${NAME:+--secret ...}` passes no secret for an
// empty and an absent variable alike. Both are "no cache".
func devcacheEnvValue(t *testing.T, log, name string) string {
	t.Helper()
	prefix := "ENV " + name + "="
	for _, line := range strings.Split(log, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	t.Fatalf("docker build's environment carried no %s entry at all: %s", name, log)
	return ""
}

// devcacheSecrets maps each dev-cache variable to the BuildKit secret id the
// Makefile passes it as and the Dockerfile mounts (#3168).
var devcacheSecrets = []struct{ name, id string }{
	{"DEVCACHE_GOPROXY", "devcache_goproxy"},
	{"DEVCACHE_NPM_REGISTRY", "devcache_npm_registry"},
}

// assertNoDevcacheBuildArg fails when docker build was handed a dev-cache
// variable as a build argument in any form (bare or with a value): a build
// argument's value is recorded in the image history.
func assertNoDevcacheBuildArg(t *testing.T, log string) {
	t.Helper()
	for _, flag := range []string{"--build-arg DEVCACHE_", "--build-arg=DEVCACHE_"} {
		if strings.Contains(log, flag) {
			t.Errorf("docker build was passed a dev-cache build argument (%s...): a build argument is recorded in the image history: %s", flag, log)
		}
	}
}

// TestBuildWorkerImage_PassesDevcacheAsSecretMountsOnly proves the Makefile
// hands each dev cache to docker as `--secret id=<id>,env=<NAME>` -- never a
// build argument, never the value on the command line -- and that the secret
// is backed by a real `export`: a value given on the make command line
// reaches the DOCKER process's own environment, which is where real docker
// reads an `env=` secret from. TestBuildWorkerImage_BuildsWithNoDevcacheVariablesSet
// leaves both unset to prove the converse: no secret is passed, and the
// variables reach that environment empty, which is "no cache" for the
// Dockerfile's `:+` guard.
func TestBuildWorkerImage_PassesDevcacheAsSecretMountsOnly(t *testing.T) {
	values := map[string]string{
		"DEVCACHE_GOPROXY":      "http://cache.example:3000",
		"DEVCACHE_NPM_REGISTRY": "http://cache.example:4873",
	}
	run := runBuildTarget(t,
		"DEVCACHE_GOPROXY="+values["DEVCACHE_GOPROXY"],
		"DEVCACHE_NPM_REGISTRY="+values["DEVCACHE_NPM_REGISTRY"],
	)
	if run.err != nil {
		t.Fatalf("make build-worker-image: %v\n%s", run.err, run.output)
	}
	log := strings.Join(run.calls, "\n")
	var build string
	for _, call := range run.calls {
		if strings.HasPrefix(call, "docker build ") {
			build = call
		}
	}
	if build == "" {
		t.Fatalf("the fake docker recorded no build call: %s", log)
	}
	for _, s := range devcacheSecrets {
		flag := "--secret id=" + s.id + ",env=" + s.name
		if got := strings.Count(build, flag); got != 1 {
			t.Errorf("docker build carried %q %d times, want once: %s", flag, got, build)
		}
		if got := strings.Count(build, "id="+s.id+","); got != 1 {
			t.Errorf("docker build named secret %s %d times, want once (from env=%s): %s", s.id, got, s.name, build)
		}
	}
	for _, call := range run.calls {
		if strings.HasPrefix(call, "ENV ") {
			continue
		}
		for name, value := range values {
			if strings.Contains(call, value) {
				t.Errorf("the %s value reached docker's command line, where it is visible to every process: %s", name, call)
			}
		}
	}
	assertNoDevcacheBuildArg(t, log)
	if v := devcacheEnvValue(t, log, "DEVCACHE_GOPROXY"); v != values["DEVCACHE_GOPROXY"] {
		t.Errorf("DEVCACHE_GOPROXY reached docker's environment as %q, want the value make was given", v)
	}
	if v := devcacheEnvValue(t, log, "DEVCACHE_NPM_REGISTRY"); v != values["DEVCACHE_NPM_REGISTRY"] {
		t.Errorf("DEVCACHE_NPM_REGISTRY reached docker's environment as %q, want the value make was given", v)
	}
}

// TestBuildWorkerImage_BuildsWithNoDevcacheVariablesSet proves the target
// still runs to completion with both unset -- the state of every build off
// this fleet -- that both reach docker's environment empty, and that docker
// is handed no dev-cache secret and no dev-cache build argument at all.
func TestBuildWorkerImage_BuildsWithNoDevcacheVariablesSet(t *testing.T) {
	run := runBuildTarget(t)
	if run.err != nil {
		t.Fatalf("make build-worker-image: %v\n%s", run.err, run.output)
	}
	log := strings.Join(run.calls, "\n")
	for _, name := range []string{"DEVCACHE_GOPROXY", "DEVCACHE_NPM_REGISTRY"} {
		if v := devcacheEnvValue(t, log, name); v != "" {
			t.Errorf("%s reached docker's environment as %q, want empty: nothing set it", name, v)
		}
	}
	if strings.Contains(log, "--secret id=devcache_") {
		t.Errorf("docker build was passed a dev-cache secret with no cache set: %s", log)
	}
	assertNoDevcacheBuildArg(t, log)
}

// TestBuildWorkerImage_PassesEveryToolchainPin proves `make
// build-worker-image` hands docker every toolchain pin Go's Build.BuildArgs
// carries, at toolchain.mk's value: a pin added to one and not the other
// fails the Dockerfile's required-argument check only at build time.
func TestBuildWorkerImage_PassesEveryToolchainPin(t *testing.T) {
	pins, err := ToolchainPins()
	if err != nil {
		t.Fatalf("ToolchainPins: %v", err)
	}
	run := runBuildTarget(t)
	if run.err != nil {
		t.Fatalf("make build-worker-image: %v\n%s", run.err, run.output)
	}
	log := strings.Join(run.calls, "\n")
	for _, pin := range pins.named() {
		if !strings.Contains(log, "--build-arg "+pin.buildArg+"="+pin.value) {
			t.Errorf("docker build was not passed --build-arg %s=%s", pin.buildArg, pin.value)
		}
	}
}
