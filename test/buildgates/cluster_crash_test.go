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

	"gopkg.in/yaml.v3"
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

// TestClusterCrashTargetProvisionsAndPassesTheCA checks that the cluster target
// generates the fixture certificates before the nodes start and hands their
// CA to the host-side tests, so the crash test can verify the nodes.
func TestClusterCrashTargetProvisionsAndPassesTheCA(t *testing.T) {
	recipe := clusterRecipe(t)
	for _, order := range [][2]string{
		{"$(GOCMD) run ./test/integration/certfixture/cmd test/integration/cluster-certs", "up -d quicbaas-node1 quicbaas-node2 quicbaas-node3"},
		{`QUICBAAS_INTEGRATION_CA_FILE="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt"`, "$(GOTEST) -v -tags integration"},
	} {
		first, then := strings.Index(recipe, order[0]), strings.Index(recipe, order[1])
		switch {
		case first < 0:
			t.Errorf("%s lacks %q", clusterCrashTarget, order[0])
		case then < 0:
			t.Errorf("%s lacks %q", clusterCrashTarget, order[1])
		case first > then:
			t.Errorf("%s runs %q after %q", clusterCrashTarget, order[0], order[1])
		}
	}
}

// TestClusterComposeNodesServeFixtureCertificates checks that every cluster
// node serves its fixture certificate, which the fixture CA verifies, rather
// than an auto-provisioned one.
func TestClusterComposeNodesServeFixtureCertificates(t *testing.T) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.cluster.yml")), &doc); err != nil {
		t.Fatalf("decode docker-compose.cluster.yml: %v", err)
	}
	services, ok := doc["services"].(map[string]any)
	if !ok {
		t.Fatal("docker-compose.cluster.yml has no services map")
	}
	for _, name := range clusterNodeServices {
		svc, ok := services[name].(map[string]any)
		if !ok {
			t.Fatalf("service %s is missing", name)
		}
		node := strings.TrimPrefix(name, "quicbaas-")
		env := map[string]bool{}
		list, _ := svc["environment"].([]any)
		for _, e := range list {
			if s, ok := e.(string); ok {
				env[s] = true
			}
		}
		// Each node must serve its own certificate, not a neighbour's.
		for _, want := range []string{
			"QUICBAAS_SECURITY_TLS_CERT_FILE=/etc/quicbaas/certs/" + node + ".crt",
			"QUICBAAS_SECURITY_TLS_KEY_FILE=/etc/quicbaas/certs/" + node + ".key",
			"QUICBAAS_SECURITY_TLS_CA_FILE=/etc/quicbaas/certs/ca.crt",
		} {
			if !env[want] {
				t.Errorf("%s environment lacks %s", name, want)
			}
		}
	}
}
