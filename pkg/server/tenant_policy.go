// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"fmt"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/agentkinds"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/tenantpolicy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
)

// tenantPolicyProvider builds the tenant sandbox and trust override provider:
// documents signed with the tenant's key (xkmssign over the KMS), verified
// through the nine-kind engine and read from the tenant's go-qrdb store. It is
// nil, nil when the daemon has no tenant store resolver, and the orchestrator
// then uses the server policies alone. Without a KMS it is an Unverified
// provider: a tenant with a stored sandbox or trust document has its spawn
// refused.
func (s *Server) tenantPolicyProvider() (*tenantpolicy.Provider, error) {
	if s.currentStoreResolver() == nil {
		return nil, nil
	}
	if s.kmsManager == nil {
		// A node without KMS cannot verify a document, but a peer (or this
		// node before a configuration change) may have stored one: only a
		// confirmed absence defers to the server policies.
		return tenantpolicy.NewUnverified(s.liveTenantStoreResolver())
	}
	return newTenantPolicyProvider(s.kmsManager, s.liveTenantStoreResolver())
}

// newTenantPolicyProvider builds the verified provider over km and stores.
// It verifies through the same generation-aware key operations the documents
// service signs with, so a document signed after a key rotation verifies.
func newTenantPolicyProvider(km *kms.KMSService, stores qrdbsdk.TenantStoreResolver) (*tenantpolicy.Provider, error) {
	adapter, err := xkmssign.New(policyKeyOps{MemoryCryptoManager: crypto.NewMemoryCryptoManager(km), kms: km}, nil)
	if err != nil {
		return nil, fmt.Errorf("tenant policy provider: %w", err)
	}
	engine, err := agentkinds.NewEngine(adapter)
	if err != nil {
		return nil, fmt.Errorf("tenant policy provider: %w", err)
	}
	store, err := policy.NewStore(stores, engine)
	if err != nil {
		return nil, fmt.Errorf("tenant policy provider: %w", err)
	}
	provider, err := tenantpolicy.New(store)
	if err != nil {
		return nil, fmt.Errorf("tenant policy provider: %w", err)
	}
	return provider, nil
}
