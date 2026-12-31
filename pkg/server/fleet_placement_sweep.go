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
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
)

// fleetPlacementSweepWidth is how many tenants are swept at once. A move
// waits for the job that holds the session, so a tenant that is moving work
// must not hold up the others.
const fleetPlacementSweepWidth = 8

// tenantPlacementSweeper sweeps one tenant; *orchestration.PlacementSweep is
// one.
type tenantPlacementSweeper interface {
	SweepTenant(ctx context.Context, tenantID string) (*orchestration.PlacementSweepResult, error)
}

// newFleetPlacementSweep builds the sweep over the same stores the facade
// serves. Agent work is never moved by it: the actuator raises a consent
// request for it and stops there.
func newFleetPlacementSweep(kv interfaces.KVStore, registry fleetregistry.FleetRegistry, sessions orchestration.AgentStore,
	load orchestration.FleetLoadReporter, staleAfter time.Duration, leader func() bool) (*orchestration.PlacementSweep, error) {
	parts, err := newFleetPlacementParts(kv, registry, sessions)
	if err != nil {
		return nil, err
	}
	fleetAdmission, err := orchestration.NewDefaultFleetAdmission(staleAfter)
	if err != nil {
		return nil, err
	}
	admission, err := orchestration.NewFleetPlacementAdmission(registry, fleetAdmission, load, nil)
	if err != nil {
		return nil, err
	}
	orders, err := orchestration.NewRelocationStore(kv)
	if err != nil {
		return nil, err
	}
	relocator, err := orchestration.NewOrderRelocator(orders)
	if err != nil {
		return nil, err
	}
	actuator, err := orchestration.NewPlacementActuator(parts.actuations, parts.consents, admission, relocator)
	if err != nil {
		return nil, err
	}
	return orchestration.NewPlacementSweep(parts.specs, parts.drift, actuator, leader)
}

// placementLeader answers whether this node is the scheduler leader. A single
// node always is. A clustered node whose leadership cannot be read is not:
// nil means there is no checker to ask, so the sweep must not start.
func placementLeader(clustered bool, checker scheduler.LeaderChecker) func() bool {
	if !clustered {
		return func() bool { return true }
	}
	if checker == nil {
		return nil
	}
	return func() bool {
		leads, err := checker.IsLeader()
		return err == nil && leads
	}
}

// startFleetPlacementSweep runs the placement sweep over every tenant on the
// scheduler's cadence until shutdown. A node missing a collaborator serves
// placement and drift but does not sweep, and says so.
func (s *Server) startFleetPlacementSweep(agents any, kv interfaces.KVStore, sessions orchestration.AgentStore) {
	load, ok := agents.(orchestration.FleetLoadReporter)
	if !ok || s.fleetRegistry == nil || sessions == nil {
		s.logger.Info("Fleet placement sweep not started: no fleet registry, session store or load reporter")
		return
	}
	if s.iamComponents == nil || s.iamComponents.GetTenantManager() == nil {
		s.logger.Info("Fleet placement sweep not started: no tenant manager to enumerate tenants")
		return
	}
	var checker scheduler.LeaderChecker
	clustering := s.schedulerClustering()
	if clustering != nil {
		checker = clustering.Leader
	}
	leader := placementLeader(config.IsClusterLikeMode(s.getEffectiveMode()), checker)
	if leader == nil {
		s.logger.Warn("Fleet placement sweep not started: scheduler leadership cannot be read on this node")
		return
	}
	sweep, err := newFleetPlacementSweep(kv, s.fleetRegistry, sessions, load, s.config.Orchestration.HeartbeatTimeout, leader)
	if err != nil {
		s.logger.Warnf("Fleet placement sweep not started: %v", err)
		return
	}
	s.runFleetPlacementSweep(sweep, &iamTenantLister{tenants: s.iamComponents.GetTenantManager()}, leader,
		s.config.Orchestration.EffectiveSweepInterval())
}

// runFleetPlacementSweep starts the sweep goroutine.
func (s *Server) runFleetPlacementSweep(sweep tenantPlacementSweeper, tenants orchestration.TenantLister, leader func() bool, interval time.Duration) {
	ctx, stop := context.WithCancel(context.Background())
	sweeps := &orchestrationSweeps{stop: stop, done: make(chan struct{})}
	s.fleetPlacementSweep = sweeps
	go func() {
		defer close(sweeps.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !leader() {
					continue
				}
				if err := s.sweepFleetPlacement(ctx, sweep, tenants); err != nil && ctx.Err() == nil {
					s.logger.WithError(err).Warn("Fleet placement sweep failed")
				}
			}
		}
	}()
	s.logger.Infof("Fleet placement sweep started (sweep=%s)", interval)
}

// stopFleetPlacementSweep stops the sweep and waits for it: an order it still
// waits on is withdrawn before the store beneath it closes.
func (s *Server) stopFleetPlacementSweep() {
	if s.fleetPlacementSweep == nil {
		return
	}
	s.fleetPlacementSweep.stop()
	<-s.fleetPlacementSweep.done
	s.fleetPlacementSweep = nil
}

// sweepFleetPlacement sweeps every tenant once, each under its own tenant
// context, and joins the failures. One tenant's failure stops no other.
func (s *Server) sweepFleetPlacement(ctx context.Context, sweep tenantPlacementSweeper, tenants orchestration.TenantLister) error {
	ids, err := tenants.ListTenantIDs(ctx)
	if err != nil {
		return fmt.Errorf("list tenants: %w", err)
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	slots := make(chan struct{}, fleetPlacementSweepWidth)
	for _, tenantID := range ids {
		slots <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			result, sweepErr := sweep.SweepTenant(orchestration.ContextWithTenant(ctx, tenantID), tenantID)
			s.logFleetPlacementSweep(result)
			if sweepErr != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("tenant %s: %w", tenantID, sweepErr))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// logFleetPlacementSweep logs the moves a sweep ordered. The raw causes are
// logged here because the stored records carry only a tenant-safe reason.
func (s *Server) logFleetPlacementSweep(result *orchestration.PlacementSweepResult) {
	if result == nil {
		return
	}
	for _, spec := range result.Specs {
		if spec.Result == nil {
			continue
		}
		for _, moved := range spec.Result.Relocated {
			s.logger.Infof("Fleet placement: tenant %s spec %s: %s work %s moved from %s to %s",
				moved.TenantID, moved.SpecName, moved.Role, moved.WorkID, moved.FromHost, moved.ToHost)
		}
		for id, cause := range spec.Result.Causes {
			s.logger.Warnf("Fleet placement: tenant %s spec %s: move %s not made: %v", result.TenantID, spec.Spec, id, cause)
		}
	}
}
