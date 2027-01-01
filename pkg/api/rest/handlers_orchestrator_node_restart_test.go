//go:build rest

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

package rest

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestOrchErrors_NodeRestartIsAConflict: a session a node restart took is
// known, so its prompt answers 409 with the reason and neither 404 nor 500.
func TestOrchErrors_NodeRestartIsAConflict(t *testing.T) {
	t.Parallel()
	for _, err := range []error{
		&orchestration.SessionProcessGoneError{SessionID: "s", Host: "h"},
		&orchestration.SessionResumeUnsupportedError{Backend: "b", SessionID: "s", Reason: "the node restarted"},
	} {
		if !isOrchConflictError(err) {
			t.Errorf("%v is not a conflict", err)
		}
		if isOrchNotFoundError(err) || isOrchInvalidInputError(err) || isOrchForbiddenError(err) {
			t.Errorf("%v maps to another status before the conflict", err)
		}
	}
}
