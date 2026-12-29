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

package orchestration

import (
	"testing"

	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// pinOnlyCapabilities is a host with no TPM: Tier 0 only.
var pinOnlyCapabilities = container.TrustCapabilities{DigestPinning: true}

// TestTrustAxisIsIndependentOfSandboxAxis documents (and pins) that the two
// axes do not interfere: an unsandboxed execution can still be digest-pinned,
// and a sandboxed one can carry no trust requirement.
func TestTrustAxisIsIndependentOfSandboxAxis(t *testing.T) {
	sandboxMode, err := sandboxpolicy.ResolveSandboxMode(sandboxpolicy.SandboxModeNone, sandboxpolicy.SandboxPolicyOptIn, nil, false)
	if err != nil {
		t.Fatalf("unexpected sandbox error: %v", err)
	}
	if sandboxMode != sandboxpolicy.SandboxModeNone {
		t.Fatalf("sandbox mode = %v, want none", sandboxMode)
	}

	trustLevel, err := container.ResolveTrustLevel(container.TrustLevelPinned, container.TrustPolicyOptIn, nil, pinOnlyCapabilities)
	if err != nil {
		t.Fatalf("unexpected trust error: %v", err)
	}
	if trustLevel != container.TrustLevelPinned {
		t.Fatalf("trust level = %v, want pinned", trustLevel)
	}
}
