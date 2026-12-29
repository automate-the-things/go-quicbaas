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

package network

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

func TestResolveSandboxNetwork(t *testing.T) {
	const operator = container.SandboxNetwork("quicbaas-agents")
	for _, requested := range []string{"", "bridge", "anything-else"} {
		got, err := ResolveSandboxNetwork(operator, requested)
		if err != nil || got != operator {
			t.Errorf("request %q = %q, %v; want the operator's network", requested, got, err)
		}
	}
	for _, requested := range []string{"host", "HOST", " Host\t"} {
		got, err := ResolveSandboxNetwork(operator, requested)
		var refused *SandboxNetworkNotAllowedError
		if !errors.As(err, &refused) {
			t.Fatalf("request %q = %v, want *SandboxNetworkNotAllowedError", requested, err)
		}
		if got != operator || refused.Effective != operator || refused.Requested != requested {
			t.Errorf("request %q: network %q, refusal %+v", requested, got, refused)
		}
	}
}
