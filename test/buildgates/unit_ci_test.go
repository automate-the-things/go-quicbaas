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

// TestUnitSupervisionIntegrationRunsInCI guards the only CI steps that run the
// unit supervision suite: the integration shards build without cgo and grant
// no privileged container, so they drop it.
func TestUnitSupervisionIntegrationRunsInCI(t *testing.T) {
	const (
		jobName = "containerruntime-integration"
		target  = "integration-test-unit"
		logFile = "unit-supervision-test.log"
		wantRun = "set -o pipefail\nmake " + target + " 2>&1 | tee " + logFile
	)
	type step struct {
		If              string `yaml:"if"`
		Uses            string `yaml:"uses"`
		Run             string `yaml:"run"`
		ContinueOnError string `yaml:"continue-on-error"`
		With            struct {
			Path string `yaml:"path"`
		} `yaml:"with"`
	}
	// runsTarget compares the make word whole, so a target whose name only
	// starts with this one does not count.
	runsTarget := func(t *testing.T, run string) bool {
		t.Helper()
		workflow, err := yaml.Marshal(map[string]any{"jobs": map[string]any{
			"job": map[string]any{"steps": []map[string]string{{"run": run}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		called, err := calledMakeTargets(string(workflow))
		if err != nil {
			t.Fatal(err)
		}
		return called[target]
	}
	if runsTarget(t, "make "+target+"-health") || !runsTarget(t, wantRun) {
		t.Fatalf("the gate does not compare the make target %s whole", target)
	}
	for _, workflow := range []string{"ci.yml", "nightly.yml"} {
		t.Run(workflow, func(t *testing.T) {
			var doc struct {
				Jobs map[string]yaml.Node `yaml:"jobs"`
			}
			if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github", "workflows", workflow)), &doc); err != nil {
				t.Fatalf("parse %s: %v", workflow, err)
			}
			node, ok := doc.Jobs[jobName]
			if !ok {
				t.Fatalf("%s has no %s job", workflow, jobName)
			}
			var job struct {
				Steps []step `yaml:"steps"`
			}
			if err := node.Decode(&job); err != nil {
				t.Fatalf("parse the %s job: %v", jobName, err)
			}
			mask, upload := -1, -1
			var suites []int
			for i, step := range job.Steps {
				if mask < 0 && strings.TrimSpace(step.Run) == "scripts/ci-mask-lan.sh" {
					mask = i
				}
				if strings.HasPrefix(step.Uses, "actions/upload-artifact@") && slices.Contains(strings.Fields(step.With.Path), logFile) {
					upload = i
				}
				if runsTarget(t, step.Run) {
					suites = append(suites, i)
				}
			}
			if len(suites) != 1 {
				t.Fatalf("the %s job has %d steps that run make %s, want 1", jobName, len(suites), target)
			}
			suite := job.Steps[suites[0]]
			if got := strings.TrimSpace(suite.Run); got != wantRun {
				t.Errorf("the suite step runs %q, want %q: a failed make must fail the step", got, wantRun)
			}
			if suite.If != "" {
				t.Errorf("the suite step has if: %q; it must run whenever the job does", suite.If)
			}
			if suite.ContinueOnError != "" {
				t.Errorf("the suite step has continue-on-error: %q; a failed test must fail the job", suite.ContinueOnError)
			}
			if mask < 0 || mask > suites[0] {
				t.Error("the job must run scripts/ci-mask-lan.sh before the suite")
			}
			if upload < suites[0] {
				t.Errorf("no upload step after the suite takes %s", logFile)
			}
		})
	}
}
