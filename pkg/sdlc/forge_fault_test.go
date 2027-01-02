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

package sdlc

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// isForgeFault reports whether the engine classifies err as the forge's fault.
func isForgeFault(err error) bool {
	fault, ok := orchestration.DeclaredFault(err)
	return ok && fault.Class == FaultForgeUnreachable
}

// namesForgeCredential reports whether spec declares exactly the forge token,
// at the path git's credential helper reads.
func namesForgeCredential(spec orchestration.WorkspaceSpec) bool {
	return slices.Equal(spec.CredentialFiles, []orchestration.WorkspaceCredentialFile{
		{Name: "forge-token", Path: WorkspaceForgeCredentialFile, HTTPS: true},
	})
}

// TestForgeFault_IsDeclaredToTheEngine: an unanswered forge call is the
// forge's fault to the engine, with the class name stored tasks carry and a
// meaning the blocked comment can quote.
func TestForgeFault_IsDeclaredToTheEngine(t *testing.T) {
	err := error(&ForgeRetriesExhaustedError{Type: ForgeGitea, Operation: "ListIssues", Attempts: 3,
		Last: &ForgeUnansweredError{Type: ForgeGitea, Operation: "ListIssues"}})
	fault, ok := orchestration.DeclaredFault(err)
	if !ok || fault.Class != "forge_unreachable" || !strings.Contains(fault.Reason, "not charged") {
		t.Fatalf("fault = %+v, %v; want a refunded forge_unreachable", fault, ok)
	}
	if !orchestration.KnownFaultClass(FaultForgeUnreachable) {
		t.Error("the engine does not know the class")
	}
	if _, ok := orchestration.FaultClassMeaning(FaultForgeUnreachable); !ok {
		t.Error("the class has no meaning for the forge comment to quote")
	}
	if isForgeFault(errors.New("sdlc: pull request head moved since it was reviewed")) {
		t.Error("a forge's answer was read as the forge's fault")
	}
}
