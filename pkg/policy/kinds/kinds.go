// Package kinds builds the one policy engine that holds every Go-coded kind.
// IAM kinds have no evaluator here: go-qrdb decides them, and the engine
// refuses an IAM document.
package kinds

import (
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/admission"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/communication"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/lifecycle"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/mount"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/network"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/pluginadmission"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/role"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/spend"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/trust"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/workloadnetwork"
	"github.com/jeremyhahn/go-quicbaas/pkg/processunit"
)

// Evaluators returns one evaluator for each kind: the nine Go-coded kinds,
// the admission kind intake documents were stored under before intake had
// its own, workload-network, process-unit and plugin-admission.
func Evaluators() []policy.Evaluator {
	return []policy.Evaluator{
		admission.Evaluator{},
		admission.LegacyEvaluator{},
		sandbox.Evaluator{},
		mount.Evaluator{},
		network.Evaluator{},
		trust.Evaluator{},
		communication.Evaluator{},
		role.Evaluator{},
		lifecycle.Evaluator{},
		spend.Evaluator{},
		workloadnetwork.Evaluator{},
		processunit.Evaluator{},
		pluginadmission.Evaluator{},
	}
}

// New returns an engine that verifies documents through v and holds an
// evaluator for every kind.
func New(v policy.Verifier) (*policy.Engine, error) {
	return policy.NewEngine(v, Evaluators()...)
}
