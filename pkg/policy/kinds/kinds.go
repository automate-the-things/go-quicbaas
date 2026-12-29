// Package kinds builds the one policy engine a daemon decides through. The
// kinds every build has are listed here; a layer above the core adds its own
// through a Registry, so this package never imports that layer. IAM kinds have
// no evaluator: go-qrdb decides them, and the engine refuses an IAM document.
package kinds

import (
	"fmt"
	"slices"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/mount"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/network"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/trust"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/workloadnetwork"
)

// Evaluators returns one evaluator for each kind the core decides: sandbox,
// mount, network, trust and workload-network.
func Evaluators() []policy.Evaluator {
	return []policy.Evaluator{
		sandbox.Evaluator{},
		mount.Evaluator{},
		network.Evaluator{},
		trust.Evaluator{},
		workloadnetwork.Evaluator{},
	}
}

// Registry collects the evaluators an engine is built from: the core kinds,
// then whatever other layers Register. It is filled while a daemon starts and
// is not safe for concurrent use.
type Registry struct {
	evals []policy.Evaluator
}

// NewRegistry returns a registry that holds the core kinds.
func NewRegistry() *Registry {
	return &Registry{evals: Evaluators()}
}

// Register adds evals, all of them or none. It refuses what the engine
// refuses: a nil evaluator, an empty kind, an IAM kind and a kind that is
// already registered.
func (r *Registry) Register(evals ...policy.Evaluator) error {
	next := append(slices.Clone(r.evals), evals...)
	if _, err := policy.NewEngine(nil, next...); err != nil {
		return fmt.Errorf("kinds: register: %w", err)
	}
	r.evals = next
	return nil
}

// Evaluators returns the registered evaluators, the core kinds first.
func (r *Registry) Evaluators() []policy.Evaluator {
	return slices.Clone(r.evals)
}

// NewEngine returns an engine that verifies documents through v and holds
// every registered evaluator.
func (r *Registry) NewEngine(v policy.Verifier) (*policy.Engine, error) {
	return policy.NewEngine(v, r.evals...)
}
