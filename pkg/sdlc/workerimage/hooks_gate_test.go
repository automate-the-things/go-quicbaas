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

package workerimage

import (
	"slices"
	"strings"
	"testing"

	softwarefactoryworker "github.com/jeremyhahn/go-quicbaas/deployments/agents/software-factory-worker"
)

// TestSmoke_ProfileHooksEachRefuse holds the gate to one probe per profile
// hook, and one for the hooks being read-only: a candidate that fails any of
// them is not promoted, and the report names the hook.
func TestSmoke_ProfileHooksEachRefuse(t *testing.T) {
	names := []string{"the worker's uid cannot change its hooks"}
	for _, hook := range softwarefactoryworker.Hooks {
		names = append(names, "the "+hook+" hook refuses ")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			var probes []softwarefactoryworker.Probe
			for _, probe := range softwarefactoryworker.Probes() {
				if strings.HasPrefix(probe.Name, name) {
					probes = append(probes, probe)
				}
			}
			if len(probes) != 1 || !probes[0].NetworkNone {
				t.Fatalf("probes = %+v, want one without a network", probes)
			}
			h := newHarness(t, testConfig())
			h.engine.failProbe = probes[0].Name

			report := h.r.Refresh(t.Context(), TriggerManual)

			assertUnchanged(t, h, report)
			if !strings.Contains(report.Error, probes[0].Name) {
				t.Fatalf("error = %q, want the hook's probe %q named", report.Error, probes[0].Name)
			}
			if !slices.Equal(h.engine.released, []string{builtCandidateID}) {
				t.Fatalf("released = %v, want the refused candidate", h.engine.released)
			}
		})
	}
}
