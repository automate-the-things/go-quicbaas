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
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestContainerRuntimeIntegrationRunsInCI guards the dedicated privileged
// harness, which cannot run inside the ordinary integration test runner.
func TestContainerRuntimeIntegrationRunsInCI(t *testing.T) {
	const jobName = "containerruntime-integration"
	for _, workflow := range []string{"ci.yml", "nightly.yml"} {
		t.Run(workflow, func(t *testing.T) {
			body := readRepoFile(t, ".github", "workflows", workflow)
			var doc struct {
				On   map[string]yaml.Node `yaml:"on"`
				Jobs map[string]yaml.Node `yaml:"jobs"`
			}
			if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
				t.Fatalf("parse %s: %v", workflow, err)
			}
			node, ok := doc.Jobs[jobName]
			if !ok {
				t.Fatalf("%s has no %s job", workflow, jobName)
			}
			var job struct {
				If              string `yaml:"if"`
				RunsOn          string `yaml:"runs-on"`
				ContinueOnError bool   `yaml:"continue-on-error"`
				Steps           []struct {
					Run             string `yaml:"run"`
					ContinueOnError bool   `yaml:"continue-on-error"`
				} `yaml:"steps"`
			}
			if err := node.Decode(&job); err != nil {
				t.Fatalf("parse %s job: %v", workflow, err)
			}
			if job.RunsOn != "ubuntu-latest" {
				t.Errorf("privileged runtime suite runs on %q, want ubuntu-latest", job.RunsOn)
			}
			if job.ContinueOnError {
				t.Error("the runtime suite job must fail when a test fails")
			}
			docker, suite, mask := -1, -1, -1
			for i, step := range job.Steps {
				if mask < 0 && strings.TrimSpace(step.Run) == "scripts/ci-mask-lan.sh" {
					mask = i
				}
				if strings.Contains(step.Run, "docker info") && strings.Contains(step.Run, "docker compose version") {
					docker = i
					if step.ContinueOnError {
						t.Error("a missing runtime must fail the job")
					}
				}
				if strings.Contains(step.Run, "make integration-test-containerruntime") {
					suite = i
					if step.ContinueOnError || !strings.Contains(step.Run, "set -o pipefail") {
						t.Error("the suite log pipeline must propagate a failed make")
					}
				}
			}
			if mask < 0 || mask > suite {
				t.Error("the job must run scripts/ci-mask-lan.sh before running the runtime integration target")
			}
			if docker < 0 || suite <= docker {
				t.Error("the job must require Docker and Compose before running the runtime integration target")
			}
			if workflow == "ci.yml" {
				if _, ok := doc.On["pull_request"]; !ok {
					t.Error("CI must run on pull requests")
				}
				const want = "${{ !cancelled() && needs.preflight.result == 'success' && needs.preflight.outputs.verdict == 'run' && needs.preflight.outputs.docs_only != 'true' && needs.preflight.outputs.code_paths != 'false' && needs.preflight.outputs.go_paths != 'false' && " + queueTerm + " }}"
				if job.If != want {
					t.Errorf("runtime suite condition = %q, want the regular Go code scope", job.If)
				}
				_, jobs := ciJobs(t, body)
				if !slices.Contains(gateNeeds(t, jobs[gateJobName]), jobName) || gateChecks(jobs[gateJobName])[jobName] != "code" {
					t.Error("CI Gate must depend on and check the runtime integration job as code")
				}
			} else {
				if _, ok := doc.On["schedule"]; !ok {
					t.Error("Nightly must run on schedule")
				}
				if job.If != "" {
					t.Errorf("nightly runtime suite has if: %q; it must run on every schedule and dispatch", job.If)
				}
				var failure struct {
					Needs []string `yaml:"needs"`
				}
				node := doc.Jobs["failure-issue"]
				if err := node.Decode(&failure); err != nil {
					t.Fatalf("parse nightly failure-issue: %v", err)
				}
				if !slices.Contains(failure.Needs, jobName) {
					t.Error("nightly failure-issue must depend on the runtime integration job")
				}
			}
		})
	}
}
