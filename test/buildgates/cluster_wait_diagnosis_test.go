package buildgates

import (
	"strings"
	"testing"
)

// TestClusterTargetsDiagnoseAFailedWait: a cluster target's clean-up removes
// the containers as soon as a wait step fails, so wait_stack.sh must print
// their state and logs first. It does so for the services WAIT_STACK_DIAGNOSE
// names, through the compose command in COMPOSE: each target exports both
// before its first wait step, with every node that runs by then. The clean-up
// stays in the EXIT trap, set before the stack starts, so it runs after the
// failed wait step has printed them.
func TestClusterTargetsDiagnoseAFailedWait(t *testing.T) {
	const (
		compose   = `export COMPOSE="$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE";`
		threeWait = `export WAIT_STACK_DIAGNOSE="quicbaas-node1 quicbaas-node2 quicbaas-node3";`
		fourWait  = `export WAIT_STACK_DIAGNOSE="quicbaas-node1 quicbaas-node2 quicbaas-node3 quicbaas-node4";`
		wait      = "bash test/integration/wait_stack.sh "
	)
	for _, target := range []string{
		"integration-test-cluster:",
		"integration-test-cluster-failover:",
		"integration-test-cluster-scheduler:",
	} {
		t.Run(strings.TrimSuffix(target, ":"), func(t *testing.T) {
			recipe := clusterTargetRecipe(t, target)
			firstWait := strings.Index(recipe, wait)
			if firstWait < 0 {
				t.Fatal("the recipe has no wait step")
			}
			for _, export := range []string{compose, threeWait} {
				if i := strings.Index(recipe, export); i < 0 || i > firstWait {
					t.Errorf("the recipe does not run %s before its first wait step", export)
				}
			}
			trap := strings.Index(recipe, "trap ")
			up := strings.Index(recipe, " up -d")
			if trap < 0 || up < 0 || trap > up || !strings.Contains(recipe[trap:up], " EXIT; \\") {
				t.Error("the recipe does not clean up in an EXIT trap set before the stack starts")
			}
			node4Up := strings.Index(recipe, "up -d quicbaas-node4;")
			if node4Up < 0 {
				return
			}
			node4Wait := strings.Index(recipe[node4Up:], wait)
			if i := strings.Index(recipe[node4Up:], fourWait); i < 0 || node4Wait < 0 || i > node4Wait {
				t.Errorf("the recipe does not run %s between node4's start and its first wait step", fourWait)
			}
		})
	}
}
