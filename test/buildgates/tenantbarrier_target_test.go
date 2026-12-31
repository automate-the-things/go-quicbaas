package buildgates

// The seal-enabled tenant barrier harness (`make integration-test-tenantbarrier`)
// runs only on a Docker host, and its clean-up removes the node with its logs.
// This gate holds, from the Makefile alone, that a failed run first prints the
// stack's state and the node's last log lines, and still fails.

import (
	"strings"
	"testing"
)

func TestTenantBarrierTargetPrintsTheNodeOnFailure(t *testing.T) {
	const target = "integration-test-tenantbarrier:"
	recipe := clusterTargetRecipe(t, target)

	compose := "$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE"
	pos := 0
	for _, step := range []string{
		compose + " run --rm -T tenantbarrier-test;",
		"RESULT=$$?;",
		"if [ $$RESULT -ne 0 ]; then",
		compose + " ps -a",
		compose + " logs --no-color --tail 60 tenantbarrier-node",
		"fi;",
		compose + " down --volumes --remove-orphans --rmi local;",
		"exit $$RESULT",
	} {
		i := strings.Index(recipe[pos:], step)
		if i < 0 {
			t.Fatalf("%s recipe lacks %q after the previous step", target, step)
		}
		pos += i + len(step)
	}
	// The diagnostics must not replace the suite's exit status.
	if strings.Contains(recipe, "RESULT=0") {
		t.Errorf("%s recipe resets RESULT; a failed suite must fail the target", target)
	}
}
