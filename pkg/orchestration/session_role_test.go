// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
)

// The role a session was spawned for is on its durable record, and survives
// the copy a pool member's spawn takes of the request.
func TestNewDurableSessionRecord_KeepsTheRole(t *testing.T) {
	t.Parallel()
	req := &SpawnSessionRequest{Backend: "bot", Role: AgentRoleReview}
	candidate, err := req.forAgent(Agent{ID: "a1", Backend: "bot"})
	if err != nil {
		t.Fatalf("forAgent: %v", err)
	}
	record := newDurableSessionRecord(candidate, "acme", "/w", "", sandboxpolicy.SandboxModeRequired, container.TrustLevelDefault, "h1:9443", false)
	if record.Role != AgentRoleReview {
		t.Fatalf("record role = %q, want %q", record.Role, AgentRoleReview)
	}
}
