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

package iam

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// reloadingPolicySet stands in for the live decorator and the attributor's
// copy of it: one enforced policy name that ABACSync replaces.
type reloadingPolicySet struct {
	mu      sync.Mutex
	current string
}

func (s *reloadingPolicySet) get() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

func (s *reloadingPolicySet) set(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = name
}

// blockingAuthorizer allows every request under the set's current policy,
// records that policy, and holds the decision open until released.
type blockingAuthorizer struct {
	set      *reloadingPolicySet
	entered  chan struct{}
	release  chan struct{}
	decidedB chan string
}

func (a *blockingAuthorizer) Authorize(context.Context, *Subject, string, string) error {
	a.decidedB <- a.set.get()
	close(a.entered)
	<-a.release
	return nil
}

// setAttributor names the set's current policy.
type setAttributor struct{ set *reloadingPolicySet }

func (a setAttributor) AttributeAllow(context.Context, *CheckRequest) (string, string) {
	return a.set.get(), "rule"
}

// swappingSync replaces the enforced policy on every reload.
type swappingSync struct {
	set  *reloadingPolicySet
	next string
}

func (s swappingSync) Sync(context.Context) error {
	s.set.set(s.next)
	return nil
}

// TestPolicyEngine_Evaluate_AttributionSurvivesConcurrentReload holds an
// allow open inside Authorize while a reload replaces the enforced policy.
// The reload must wait for the decision, so the response names the policy
// that decided the request, never the one loaded after it.
func TestPolicyEngine_Evaluate_AttributionSurvivesConcurrentReload(t *testing.T) {
	set := &reloadingPolicySet{current: "policy-a"}
	authz := &blockingAuthorizer{
		set:      set,
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
		decidedB: make(chan string, 1),
	}
	engine := NewPolicyEngine(PolicyEngineOptions{
		RBACAuthorizer:  authz,
		AllowAttributor: setAttributor{set: set},
		ABACSync:        swappingSync{set: set, next: "policy-b"},
	})

	type result struct {
		resp *CheckResponse
		err  error
	}
	evaluated := make(chan result, 1)
	go func() {
		resp, err := engine.Evaluate(context.Background(), &CheckRequest{
			Subject:  Subject{ID: "alice", TenantID: "acme", Authenticated: true},
			Resource: "db:orders",
			Action:   "read",
		})
		evaluated <- result{resp, err}
	}()
	<-authz.entered

	synced := make(chan error, 1)
	go func() { synced <- engine.SyncABAC(context.Background()) }()

	// The reload must not run while the decision is open.
	select {
	case err := <-synced:
		t.Fatalf("reload completed during an open decision (err=%v)", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(authz.release)

	got := <-evaluated
	require.NoError(t, got.err)
	require.True(t, got.resp.Allowed)
	decided := <-authz.decidedB
	assert.Equal(t, "policy-a", decided)
	assert.Equal(t, decided, got.resp.MatchedPolicy,
		"attribution names the policy that decided the request")

	require.NoError(t, <-synced)
	assert.Equal(t, "policy-b", set.get(), "the reload runs once the decision is done")
}
