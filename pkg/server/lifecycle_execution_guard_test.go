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

package server

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestOrchestrationExecutionGuard_DefaultConfigRefusesEveryCommand: the
// shipped configuration names no verification command (owner decision F7),
// so the guard the daemon builds from it refuses even the standard shapes
// until the operator lists them.
func TestOrchestrationExecutionGuard_DefaultConfigRefusesEveryCommand(t *testing.T) {
	srv := &Server{config: config.DefaultConfig()}
	guard, err := srv.executionGuard()
	if err != nil {
		t.Fatalf("executionGuard: %v", err)
	}
	for _, command := range []string{"make test", "make build", "make lint", "make security"} {
		err := guard.CheckCommand("tests pass", command)
		var refused *orchestration.CommandRefusedError
		if !errors.As(err, &refused) {
			t.Fatalf("CheckCommand(%q) = %v, want *orchestration.CommandRefusedError", command, err)
		}
	}
}
