// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package orchestration

import "testing"

func TestAgentServiceSupportsSessionRotation(t *testing.T) {
	svc, err := NewAgentService(NewInMemoryAgentStore(), nil, &agentTestLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	reporter, ok := svc.(interface{ SupportsSessionRotation() bool })
	if !ok {
		t.Fatalf("%T does not report session rotation", svc)
	}
	if !reporter.SupportsSessionRotation() {
		t.Error("SupportsSessionRotation() = false, want true")
	}
	if _, err := RotationServiceFrom(svc, "test"); err != nil {
		t.Errorf("RotationServiceFrom: %v", err)
	}
}
