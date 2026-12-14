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
	"context"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// fleetPlacementSessionRole names the placement role of a session. A
// SessionRecord carries no role yet (open question 2 of
// docs/agent-fleet/placement.md), so the one classification the record
// supports is used: a local session (BackendLocal) ran on the control plane,
// which no placement spec governs, and a remote session is agent work, with
// or without a recorded host. A remote session with no recorded host is then
// refused by the drift report as unnameable, not dropped from it.
func fleetPlacementSessionRole(record *orchestration.SessionRecord) string {
	if record.BackendLocal {
		return ""
	}
	return "agent"
}

// bindFleetPlacement binds the facade's fleet placement service to a spec
// store over kv and a drift reporter over the fleet registry and the
// session store. A facade that serves no fleet placement is left alone.
func bindFleetPlacement(svc any, kv interfaces.KVStore, registry orchestration.FleetRegistry, sessions orchestration.AgentStore) error {
	provider, ok := svc.(service.FleetPlacementProvider)
	if !ok {
		return nil
	}
	binder, ok := provider.FleetPlacement().(service.FleetPlacementBinder)
	if !ok {
		return nil
	}
	specs, err := orchestration.NewPlacementStore(kv)
	if err != nil {
		return err
	}
	inventory, err := orchestration.NewFleetInventory(registry)
	if err != nil {
		return err
	}
	// Sessions carry no role, so only agent work is observed: a report for
	// any other role is refused rather than reported clean.
	work, err := orchestration.NewSessionWorkSourceForRoles(sessions, fleetPlacementSessionRole, "agent")
	if err != nil {
		return err
	}
	drift, err := orchestration.NewDriftReporter(specs, inventory, work)
	if err != nil {
		return err
	}
	consents, err := orchestration.NewConsentLedger(kv)
	if err != nil {
		return err
	}
	binder.BindFleetPlacement(specs, drift)
	if consentBinder, ok := provider.FleetPlacement().(service.FleetPlacementConsentBinder); ok {
		consentBinder.BindFleetPlacementConsent(consents)
	}
	// The actuation records are listed from the ledger the placement sweep
	// writes: the same keyspace of the same KV.
	actuations, err := orchestration.NewActuationLedger(kv)
	if err != nil {
		return err
	}
	if actuationBinder, ok := provider.FleetPlacement().(service.FleetPlacementActuationBinder); ok {
		actuationBinder.BindFleetPlacementActuations(actuations)
	}
	return nil
}

// newPlacementSweep builds the reconciler that carries placement out: every
// actuated spec of every tenant is read for drift, and the actuator moves what
// it may. Destinations are admitted against the fleet registry with the
// default fleet admission, staleAfter as its stale bound and the agent
// service's live load; a move respawns the session pinned to the destination
// and then closes the source.
//
// Consent-gated moves are not enabled. Agent work is needs_consent, and its
// custody cannot be relocated yet (open question 3 of
// docs/agent-fleet/placement.md), so the sweep records it as
// custody_unavailable and leaves it where it is.
func newPlacementSweep(kv interfaces.KVStore, registry orchestration.FleetRegistry, sessions orchestration.AgentStore, agents orchestration.SessionSpawnCloser, staleAfter time.Duration, tenants orchestration.TenantLister) (*orchestration.PlacementReconciler, error) {
	if tenants == nil {
		return nil, orchestration.ErrPlacementReconcilerIncomplete
	}
	specs, err := orchestration.NewPlacementStore(kv)
	if err != nil {
		return nil, err
	}
	inventory, err := orchestration.NewFleetInventory(registry)
	if err != nil {
		return nil, err
	}
	work, err := orchestration.NewSessionWorkSourceForRoles(sessions, fleetPlacementSessionRole, "agent")
	if err != nil {
		return nil, err
	}
	drift, err := orchestration.NewDriftReporter(specs, inventory, work)
	if err != nil {
		return nil, err
	}
	records, err := orchestration.NewActuationLedger(kv)
	if err != nil {
		return nil, err
	}
	if staleAfter <= 0 {
		staleAfter = orchestration.DefaultFleetHeartbeatTimeout
	}
	fleetAdmission, err := orchestration.NewDefaultFleetAdmission(staleAfter)
	if err != nil {
		return nil, err
	}
	load, _ := agents.(orchestration.FleetLoadReporter)
	admission, err := orchestration.NewFleetDestinationAdmission(registry, fleetAdmission, load)
	if err != nil {
		return nil, err
	}
	relocator, err := orchestration.NewSessionRelocator(sessions, registry, agents)
	if err != nil {
		return nil, err
	}
	actuator, err := orchestration.NewActuator(relocator, admission, records)
	if err != nil {
		return nil, err
	}
	return orchestration.NewPlacementReconciler(specs, drift, actuator, tenants.ListTenantIDs)
}

// placementSweep is the running placement reconciler: stop ends it and done
// closes when it has.
type placementSweep struct {
	stop context.CancelFunc
	done chan struct{}
}

// startPlacementSweep runs the reconciler on its interval until shutdown. A
// failed pass is a warning: the drift it would have acted on is acted on by
// the next one.
func (s *Server) startPlacementSweep(reconciler *orchestration.PlacementReconciler, interval time.Duration) {
	if interval <= 0 {
		interval = orchestration.DefaultPlacementSweepInterval
	}
	ctx, stop := context.WithCancel(context.Background())
	sweep := &placementSweep{stop: stop, done: make(chan struct{})}
	s.placementSweep = sweep
	go func() {
		defer close(sweep.done)
		reconciler.Run(ctx, interval, func(err error) {
			if ctx.Err() == nil {
				s.logger.WithError(err).Warn("fleet placement: sweep pass failed; it is retried on the next sweep")
			}
		})
	}()
	s.logger.Infof("Fleet placement sweep started (sweep=%s)", interval)
}

// stopPlacementSweep ends the sweep and waits for it.
func (s *Server) stopPlacementSweep() {
	if s.placementSweep == nil {
		return
	}
	s.placementSweep.stop()
	<-s.placementSweep.done
	s.placementSweep = nil
}
