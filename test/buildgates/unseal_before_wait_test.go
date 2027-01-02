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
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// unsealGate is the recipe text that unseals a Compose stack's nodes.
const unsealGate = "wait_stack.sh unseal-services "

var (
	makeTargetRE = regexp.MustCompile(`(?m)^([a-z][a-z0-9-]*):`)
	// wholeStackUpRE matches an `up -d` that names no service: it starts the
	// services that depend on a healthy node too, and blocks on them.
	wholeStackUpRE = regexp.MustCompile(` up -d *(;|$|\\)`)
)

// waitsForHealth reports whether a recipe line blocks until a Compose service
// is healthy: an `up --wait`, an `up` of the whole stack, a `run` that starts
// its dependencies, or a poll of the health status.
func waitsForHealth(line string) bool {
	if strings.Contains(line, `= "healthy" ]`) {
		return true
	}
	if !strings.Contains(line, "$(DOCKER_COMPOSE)") {
		return false
	}
	switch {
	case strings.Contains(line, " up "):
		return strings.Contains(line, " --wait") || wholeStackUpRE.MatchString(line)
	case strings.Contains(line, " run "):
		return !strings.Contains(line, " --no-deps ")
	}
	return false
}

// unsealOrderProblem names why a recipe whose nodes start sealed would wait
// for the health of a node nobody has unsealed. It returns "" when the recipe
// unseals the nodes before its first health wait and still waits after it.
func unsealOrderProblem(recipe string) string {
	unsealed, waited := false, false
	for _, line := range strings.Split(recipe, "\n") {
		switch {
		case strings.Contains(line, unsealGate):
			unsealed = true
		case waitsForHealth(line):
			if !unsealed {
				return "it waits for a healthy node before it unseals one: " + strings.TrimSpace(line)
			}
			waited = true
		}
	}
	switch {
	case !unsealed:
		return "it never unseals its nodes"
	case !waited:
		return "it never waits for a healthy node after the unseal"
	}
	return ""
}

func readMakefile(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestHarnessUnsealsBeforeItWaitsForHealth: a sealed node refuses the health
// routes, so a node that starts sealed is never healthy until it is unsealed.
// Every target that starts such a node unseals it before its first health
// wait, and keeps that wait.
func TestHarnessUnsealsBeforeItWaitsForHealth(t *testing.T) {
	makefile := readMakefile(t)
	targets := map[string]bool{
		"integration-test":               true,
		"integration-bench":              true,
		"integration-test-tenantbarrier": true,
		"integration-test-agents":        true,
	}
	for _, m := range makeTargetRE.FindAllStringSubmatch(makefile, -1) {
		if strings.Contains(makeRecipe(makefile, m[1]), unsealGate) {
			targets[m[1]] = true
		}
	}
	for target := range targets {
		t.Run(target, func(t *testing.T) {
			recipe := makeRecipe(makefile, target)
			if recipe == "" {
				t.Fatalf("the Makefile has no recipe for %s", target)
			}
			if problem := unsealOrderProblem(recipe); problem != "" {
				t.Errorf("make %s: %s", target, problem)
			}
		})
	}
}

// TestIntegrationTestReportsAFailedUnseal: when the unseal fails,
// integration-test prints the node status and the logs, removes the stack and
// stops, as it does when the health wait fails.
func TestIntegrationTestReportsAFailedUnseal(t *testing.T) {
	recipe := makeRecipe(readMakefile(t), "integration-test")
	_, after, found := strings.Cut(recipe, "if ! bash test/integration/"+unsealGate)
	if !found {
		t.Fatal("make integration-test does not branch on a failed unseal")
	}
	branch, _, found := strings.Cut(after, "\n\tfi; \\")
	if !found {
		t.Fatal("the failed-unseal branch of make integration-test has no end")
	}
	at := 0
	for _, want := range []string{" ps; ", " logs --tail=", " down --volumes --remove-orphans", "TORN_DOWN=1; ", "exit 1; "} {
		i := strings.Index(branch[at:], want)
		if i < 0 {
			t.Fatalf("the failed-unseal branch of make integration-test lacks %q, or has it out of order", want)
		}
		at += i + len(want)
	}
}

// TestUnsealOrderProblem shows that the check names each wrong order.
func TestUnsealOrderProblem(t *testing.T) {
	const (
		start    = "\t$(DOCKER_COMPOSE) -p p -f f up -d node; \\\n"
		unseal   = "\tCOMPOSE=c bash test/integration/wait_stack.sh unseal-services ca 120 node || exit 1; \\\n"
		upWait   = "\t$(DOCKER_COMPOSE) -p p -f f up -d --wait node; \\\n"
		upAll    = "\t$(DOCKER_COMPOSE) -p p -f f up -d; \\\n"
		run      = "\t$(DOCKER_COMPOSE) -p p -f f run --rm -T runner; \\\n"
		prebuild = "\t$(DOCKER_COMPOSE) -p p -f f run --rm -T --no-deps runner; \\\n"
		poll     = "\t\tif [ \"$$STATUS\" = \"healthy\" ]; then \\\n"
	)
	for name, tc := range map[string]struct {
		recipe string
		want   string
	}{
		"poll after the unseal":        {start + prebuild + unseal + poll, ""},
		"up --wait after the unseal":   {start + unseal + upWait, ""},
		"run after the unseal":         {start + unseal + run, ""},
		"poll before the unseal":       {start + poll + unseal, "before it unseals"},
		"up --wait before the unseal":  {upWait + unseal, "before it unseals"},
		"whole stack before unseal":    {upAll + unseal, "before it unseals"},
		"run before the unseal":        {start + run + unseal, "before it unseals"},
		"no unseal":                    {start, "never unseals"},
		"no health wait after unseal":  {start + unseal, "never waits"},
		"a second wait does not count": {upWait + unseal + upWait, "before it unseals"},
	} {
		t.Run(name, func(t *testing.T) {
			got := unsealOrderProblem(tc.recipe)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("unsealOrderProblem = %q, want %q", got, tc.want)
			}
		})
	}
}
