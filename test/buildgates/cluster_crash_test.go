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
	"strings"
	"testing"
)

// clusterCrashTarget is the Makefile target that runs the cluster suite,
// including the all-voter SIGKILL durability test.
const clusterCrashTarget = "integration-test-cluster:"

// clusterRecipe returns the integration-test-cluster recipe: from the target
// line to the next blank line.
func clusterRecipe(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	text := string(data)
	start := strings.Index(text, "\n"+clusterCrashTarget)
	if start < 0 {
		t.Fatalf("Makefile has no %s target", clusterCrashTarget)
	}
	recipe := text[start+1:]
	if end := strings.Index(recipe, "\n\n"); end >= 0 {
		recipe = recipe[:end]
	}
	return recipe
}

// TestClusterCrashTargetNamesEveryJoinedNode checks that the crash test is
// given every node that joined the cluster: a joined node it does not crash
// keeps a live copy of the data and masks durability failures on the others.
func TestClusterCrashTargetNamesEveryJoinedNode(t *testing.T) {
	recipe := clusterRecipe(t)
	var line string
	for _, l := range strings.Split(recipe, "\n") {
		if strings.Contains(l, "QUICBAAS_CLUSTER_CONTAINERS=") {
			line = l
			break
		}
	}
	if line == "" {
		t.Fatalf("%s sets no QUICBAAS_CLUSTER_CONTAINERS", clusterCrashTarget)
	}
	for _, node := range []string{"quicbaas-node1", "quicbaas-node2", "quicbaas-node3", "quicbaas-node4"} {
		if !strings.Contains(line, node+" ") && !strings.Contains(line, node+"|") {
			t.Errorf("QUICBAAS_CLUSTER_CONTAINERS does not name %s: %s", node, strings.TrimSpace(line))
		}
	}
}
