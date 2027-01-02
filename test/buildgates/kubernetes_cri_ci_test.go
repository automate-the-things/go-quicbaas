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
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestKubernetesCRIIntegrationRunsInCI guards the only CI step that runs the
// Kubernetes CRI suite: the integration shards build without cgo and grant no
// privileged container, so they drop it.
func TestKubernetesCRIIntegrationRunsInCI(t *testing.T) {
	const jobName = "containerruntime-integration"
	var doc struct {
		Jobs map[string]yaml.Node `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github", "workflows", "ci.yml")), &doc); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	node, ok := doc.Jobs[jobName]
	if !ok {
		t.Fatalf("ci.yml has no %s job", jobName)
	}
	var job struct {
		Steps []struct {
			Run string `yaml:"run"`
		} `yaml:"steps"`
	}
	if err := node.Decode(&job); err != nil {
		t.Fatalf("parse the %s job: %v", jobName, err)
	}
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "set -o pipefail") && strings.Contains(step.Run, "make integration-test-kubernetes-cri") {
			return
		}
	}
	t.Errorf("the %s job has no step that runs make integration-test-kubernetes-cri with set -o pipefail", jobName)
}
