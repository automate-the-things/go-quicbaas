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

package agentkinds

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/kinds"
)

// TestNewEngineHoldsEveryKind: a build with the agent base decides the same
// kinds as before the agent ones left pkg/policy.
func TestNewEngineHoldsEveryKind(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []policy.Kind{
		policy.KindIntake, policy.KindSandbox, policy.KindMount, policy.KindNetwork, policy.KindTrust,
		policy.KindCommunication, policy.KindRole, policy.KindLifecycle, policy.KindSpend,
		policy.KindAdmission, policy.KindWorkloadNetwork,
	}
	for _, k := range want {
		if !e.Has(k) {
			t.Errorf("engine has no evaluator for %q", k)
		}
	}
	reg := kinds.NewRegistry()
	if err := Register(reg); err != nil {
		t.Fatal(err)
	}
	if got := len(reg.Evaluators()); got != len(want) {
		t.Errorf("registry holds %d evaluators, want %d", got, len(want))
	}
}

func TestRegisterTwiceIsRefused(t *testing.T) {
	reg := kinds.NewRegistry()
	if err := Register(reg); err != nil {
		t.Fatal(err)
	}
	if err := Register(reg); !errors.Is(err, policy.ErrDuplicateKind) {
		t.Errorf("second Register = %v, want ErrDuplicateKind", err)
	}
}
