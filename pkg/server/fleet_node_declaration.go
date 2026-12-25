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

package server

import (
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// bindFleetNodeDeclarations binds the facade's fleet node declarations to the
// tenant-routed KV. A facade that serves none is left alone.
func bindFleetNodeDeclarations(svc any, kv interfaces.KVStore) error {
	provider, ok := svc.(service.FleetNodeDeclarationProvider)
	if !ok {
		return nil
	}
	binder, ok := provider.FleetNodeDeclarations().(service.FleetNodeDeclarationBinder)
	if !ok {
		return nil
	}
	return binder.BindFleetNodeDeclarations(kv)
}
