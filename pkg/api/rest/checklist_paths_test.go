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

//go:build rest

package rest

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

var (
	// checklistPath matches a REST path as the checklist writes one: under
	// /api/, or a root /health or /metrics path. The leading group keeps file
	// paths and the tail of a longer path out.
	checklistPath = regexp.MustCompile("(?m)(^|[\\s`|'\"]|:[0-9]+)(/api/[a-z0-9/_-]+|/health[a-z/]*|/metrics[a-z/]*)")
	// checklistPort matches the port of a URL or scrape target.
	checklistPort = regexp.MustCompile(`example\.com:([0-9]+)|localhost:([0-9]+)`)
)

// checklistUnserved returns the REST paths in doc that Routes() does not serve
// with GET, and the number of paths it looked at.
func checklistUnserved(doc string) (unserved []string, checked int) {
	served := map[string]bool{}
	for _, spec := range Routes() {
		if spec.Method == "GET" {
			served[spec.Pattern] = true
		}
	}
	for _, m := range checklistPath.FindAllStringSubmatch(doc, -1) {
		checked++
		if !served[m[2]] && !slices.Contains(unserved, m[2]) {
			unserved = append(unserved, m[2])
		}
	}
	return unserved, checked
}

// TestProductionChecklistPathsAreServed holds every REST path and every port
// in the production checklist to the served route table and to the ports of
// the example cluster (go-quicbaas#1696).
func TestProductionChecklistPathsAreServed(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/deployment/production-checklist.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)

	unserved, checked := checklistUnserved(doc)
	if checked == 0 {
		t.Error("the checklist names no REST path, so this test checks nothing")
	}
	for _, path := range unserved {
		t.Errorf("the checklist names GET %s, which no route serves", path)
	}

	// REST, gRPC and Raft of configs/raft-3-node, and node_exporter's own port.
	ports := []string{"8081", "9091", "63000", "9100"}
	for _, m := range checklistPort.FindAllStringSubmatch(doc, -1) {
		if port := m[1] + m[2]; !slices.Contains(ports, port) {
			t.Errorf("the checklist addresses a node at %s, want one of the ports %v", m[0], ports)
		}
	}
}

// TestChecklistUnservedFindsWrongPaths proves the check can fail: root health
// and metrics paths are not quicbaas routes.
func TestChecklistUnservedFindsWrongPaths(t *testing.T) {
	got, checked := checklistUnserved("GET `/health/ready`\ncurl https://localhost:8081/metrics\nGET /api/v1/health/ready\n/etc/quicbaas/metrics")
	if want := []string{"/health/ready", "/metrics"}; !slices.Equal(got, want) || checked != 3 {
		t.Errorf("unserved = %v of %d paths, want %v of 3", got, checked, want)
	}
}
