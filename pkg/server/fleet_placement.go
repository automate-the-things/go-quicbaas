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
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// The placement roles the session store records.
const (
	fleetPlacementRoleAgent  = "agent"
	fleetPlacementRoleReview = "review"
)

// fleetPlacementSessionRole names the placement role of a session. A local
// session (BackendLocal) ran on the control plane, which no placement spec
// governs. A remote session spawned as a reviewer is review work and any
// other is agent work, including a record written before sessions kept their
// role: agent work is never moved without consent. A remote session with no
// recorded host keeps its role, so the drift report refuses it as unnameable
// instead of dropping it.
func fleetPlacementSessionRole(record *orchestration.SessionRecord) string {
	switch {
	case record.BackendLocal:
		return ""
	case record.Role == orchestration.AgentRoleReview:
		return fleetPlacementRoleReview
	default:
		return fleetPlacementRoleAgent
	}
}

// fleetPlacementParts are the stores and the drift reporter that both the
// facade and the placement sweep read.
type fleetPlacementParts struct {
	specs      orchestration.PlacementStore
	drift      *orchestration.DriftReporter
	consents   orchestration.ConsentLedger
	actuations orchestration.ActuationLedger
}

// newFleetPlacementParts builds the stores over kv and the drift reporter
// over the fleet registry and the session store.
func newFleetPlacementParts(kv interfaces.KVStore, registry fleetregistry.FleetRegistry, sessions orchestration.AgentStore) (*fleetPlacementParts, error) {
	specs, err := orchestration.NewPlacementStore(kv)
	if err != nil {
		return nil, err
	}
	inventory, err := orchestration.NewFleetInventory(registry)
	if err != nil {
		return nil, err
	}
	// No session is recorded as any other role (ci among them), so a report
	// for one is refused rather than reported clean.
	work, err := orchestration.NewSessionWorkSourceForRoles(sessions, fleetPlacementSessionRole,
		fleetPlacementRoleAgent, fleetPlacementRoleReview)
	if err != nil {
		return nil, err
	}
	drift, err := orchestration.NewDriftReporter(specs, inventory, work)
	if err != nil {
		return nil, err
	}
	consents, err := orchestration.NewConsentLedger(kv)
	if err != nil {
		return nil, err
	}
	actuations, err := orchestration.NewActuationLedger(kv)
	if err != nil {
		return nil, err
	}
	return &fleetPlacementParts{specs: specs, drift: drift, consents: consents, actuations: actuations}, nil
}

// bindFleetPlacement binds the facade's fleet placement service to a spec
// store over kv and a drift reporter over the fleet registry and the
// session store. A facade that serves no fleet placement is left alone.
func bindFleetPlacement(svc any, kv interfaces.KVStore, registry fleetregistry.FleetRegistry, sessions orchestration.AgentStore) error {
	provider, ok := svc.(service.FleetPlacementProvider)
	if !ok {
		return nil
	}
	binder, ok := provider.FleetPlacement().(service.FleetPlacementBinder)
	if !ok {
		return nil
	}
	parts, err := newFleetPlacementParts(kv, registry, sessions)
	if err != nil {
		return err
	}
	binder.BindFleetPlacement(parts.specs, parts.drift)
	if consentBinder, ok := provider.FleetPlacement().(service.FleetPlacementConsentBinder); ok {
		consentBinder.BindFleetPlacementConsent(parts.consents)
	}
	if actuationBinder, ok := provider.FleetPlacement().(service.FleetPlacementActuationBinder); ok {
		actuationBinder.BindFleetPlacementActuations(parts.actuations)
	}
	return nil
}
