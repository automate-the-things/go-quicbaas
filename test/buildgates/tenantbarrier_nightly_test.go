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

// TestTenantBarrierSuiteRunsNightly holds that the tenantbarrier suite, which
// the base integration run excludes, runs in nightly.yml on the seal-enabled
// harness on every schedule and dispatch, fails the job when the suite fails,
// keeps the log whether it passed or failed, and reaches failure-issue.
func TestTenantBarrierSuiteRunsNightly(t *testing.T) {
	var doc struct {
		Jobs map[string]struct {
			If    string   `yaml:"if"`
			Needs []string `yaml:"needs"`
			Steps []struct {
				If   string         `yaml:"if"`
				Uses string         `yaml:"uses"`
				Run  string         `yaml:"run"`
				With map[string]any `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github", "workflows", "nightly.yml")), &doc); err != nil {
		t.Fatalf("parse nightly.yml: %v", err)
	}
	job, ok := doc.Jobs["tenantbarrier-integration"]
	if !ok {
		t.Fatal("nightly.yml has no tenantbarrier-integration job")
	}
	if job.If != "" {
		t.Errorf("tenantbarrier-integration has if: %q; it must run on every schedule and dispatch", job.If)
	}
	run, upload := -1, -1
	for i, s := range job.Steps {
		if strings.Contains(s.Run, "make integration-test-tenantbarrier") {
			run = i
			if !strings.Contains(s.Run, "set -o pipefail") {
				t.Errorf("the suite step lacks set -o pipefail, so tee hides a failed suite")
			}
			if !strings.Contains(s.Run, "tee tenantbarrier-test.log") {
				t.Errorf("the suite step does not tee its output into tenantbarrier-test.log")
			}
		}
		if strings.HasPrefix(s.Uses, "actions/upload-artifact@") {
			upload = i
			if s.If != "always()" {
				t.Errorf("the upload step has if: %q, want always()", s.If)
			}
			path, _ := s.With["path"].(string)
			if !strings.Contains(path, "tenantbarrier-test.log") {
				t.Errorf("the upload step's path %q does not keep tenantbarrier-test.log", path)
			}
		}
	}
	if run < 0 {
		t.Fatal("no tenantbarrier-integration step runs make integration-test-tenantbarrier")
	}
	if upload < run {
		t.Errorf("no upload-artifact step after the suite step keeps tenantbarrier-test.log")
	}
	needed := false
	for _, n := range doc.Jobs["failure-issue"].Needs {
		if n == "tenantbarrier-integration" {
			needed = true
		}
	}
	if !needed {
		t.Errorf("failure-issue does not need tenantbarrier-integration, so a red suite opens no issue")
	}
}

// TestSealLaneExclusionNamesItsJob holds that the base run's
// SEAL_LANE_PKGS_RE exclusion names the job that runs the excluded packages,
// so the exclusion cannot again hide a suite.
func TestSealLaneExclusionNamesItsJob(t *testing.T) {
	compose := readRepoFile(t, "test", "integration", "docker-compose.integration.yml")
	if !strings.Contains(compose, "SEAL_LANE_PKGS_RE='/(tenantbarrier)$$'") {
		t.Fatal("docker-compose.integration.yml no longer excludes the tenantbarrier package through SEAL_LANE_PKGS_RE")
	}
	if !strings.Contains(compose, "nightly.yml's tenantbarrier-integration job") {
		t.Errorf("the SEAL_LANE_PKGS_RE exclusion does not name nightly.yml's tenantbarrier-integration job")
	}
}

// TestTenantBarrierRunnerKeepsGoSum holds that the tenantbarrier-test service
// in docker-compose.seal.yml keeps go.sum. The runner builds from the
// integration Dockerfile, where go.sum is the integrity record and go runs
// with -mod=readonly, so deleting go.sum stops `go test` before any test runs.
func TestTenantBarrierRunnerKeepsGoSum(t *testing.T) {
	// Other services write command: as a list, so only tenantbarrier-test is
	// decoded into the typed struct.
	var doc struct {
		Services map[string]yaml.Node `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.seal.yml")), &doc); err != nil {
		t.Fatalf("parse docker-compose.seal.yml: %v", err)
	}
	node, ok := doc.Services["tenantbarrier-test"]
	if !ok {
		t.Fatal("docker-compose.seal.yml has no tenantbarrier-test service")
	}
	var svc struct {
		Build struct {
			Dockerfile string `yaml:"dockerfile"`
		} `yaml:"build"`
		Command string `yaml:"command"`
	}
	if err := node.Decode(&svc); err != nil {
		t.Fatalf("decode the tenantbarrier-test service: %v", err)
	}
	if svc.Build.Dockerfile != "test/integration/Dockerfile" {
		t.Errorf("tenantbarrier-test builds from %q, want test/integration/Dockerfile", svc.Build.Dockerfile)
	}
	if strings.Contains(svc.Command, "rm -f go.sum") {
		t.Errorf("tenantbarrier-test command deletes go.sum; under the integration Dockerfile go runs with -mod=readonly and needs it")
	}
}
