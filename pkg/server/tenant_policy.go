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

	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/kinds"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/tenantpolicy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
)

// tenantPolicyProvider builds the tenant sandbox and trust override provider:
// documents signed with the tenant's key (xkmssign over the KMS), verified
// through the nine-kind engine and read from the tenant's go-qrdb store. It is
// nil, nil when the daemon has no KMS or no tenant store resolver, and the
// orchestrator then uses the server policies alone.
func (s *Server) tenantPolicyProvider() (*tenantpolicy.Provider, error) {
	if s.kmsManager == nil || s.currentStoreResolver() == nil {
		return nil, nil
	}
	adapter, err := xkmssign.New(crypto.NewMemoryCryptoManager(s.kmsManager), nil)
	if err != nil {
		return nil, fmt.Errorf("tenant policy provider: %w", err)
	}
	engine, err := kinds.New(adapter)
	if err != nil {
		return nil, fmt.Errorf("tenant policy provider: %w", err)
	}
	store, err := policy.NewStore(s.liveTenantStoreResolver(), engine)
	if err != nil {
		return nil, fmt.Errorf("tenant policy provider: %w", err)
	}
	provider, err := tenantpolicy.New(store)
	if err != nil {
		return nil, fmt.Errorf("tenant policy provider: %w", err)
	}
	return provider, nil
}
