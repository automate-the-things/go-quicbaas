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

// Package agentkinds adds the agent base's policy kinds to the core ones. The
// core's pkg/policy/kinds does not know them, so a build without the agent
// base has an engine without them.
package agentkinds

import (
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/admission"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/communication"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/lifecycle"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/role"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/spend"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/kinds"
)

// Register adds the agent base's kinds to reg: intake, the admission kind
// intake documents were stored under before intake had its own,
// communication, role, lifecycle and spend.
func Register(reg *kinds.Registry) error {
	return reg.Register(
		admission.Evaluator{},
		admission.LegacyEvaluator{},
		communication.Evaluator{},
		role.Evaluator{},
		lifecycle.Evaluator{},
		spend.Evaluator{},
	)
}

// NewEngine returns the engine of a build with the agent base: it verifies
// documents through v and holds the core kinds and the agent base's.
func NewEngine(v policy.Verifier) (*policy.Engine, error) {
	reg := kinds.NewRegistry()
	if err := Register(reg); err != nil {
		return nil, err
	}
	return reg.NewEngine(v)
}
