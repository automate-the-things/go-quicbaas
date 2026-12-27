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

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// gdprDeletionSweepInterval is how often the server processes the GDPR
// deletion requests whose grace window has ended. Grace windows are counted
// in days, so an hourly pass is well inside the promise.
const gdprDeletionSweepInterval = time.Hour

// gdprDeletionPassTimeout bounds one pass: the backend store needs a deadline
// on every call.
const gdprDeletionPassTimeout = 5 * time.Minute

// expiredDeletionProcessor processes the pending deletion requests whose
// grace window has ended. *iam.GDPRManager implements it.
type expiredDeletionProcessor interface {
	ProcessExpiredDeletions(ctx context.Context, now time.Time) (iam.ExpiredDeletionReport, error)
}

// gdprManagerOf returns the GDPR manager of the server's own IAM components,
// or nil when there is none to sweep. It asserts the concrete type rather than
// calling through the service interface, so a partial IAMComponents (one that
// does not carry the server-built GDPR manager) is never asked for it.
func gdprManagerOf(components service.IAMComponents) *iam.GDPRManager {
	built, ok := components.(*iamComponents)
	if !ok || built == nil {
		return nil
	}
	return built.GetGDPRManager()
}

// startGDPRDeletionSweep processes the expired GDPR deletion requests once at
// start and then every gdprDeletionSweepInterval until shutdown.
func (s *Server) startGDPRDeletionSweep(processor expiredDeletionProcessor) {
	// Re-attached IAM components replace the loop rather than leaking it.
	s.stopGDPRDeletionSweep()
	ctx, stop := context.WithCancel(context.Background())
	loop := &orchestrationSweeps{stop: stop, done: make(chan struct{})}
	s.gdprDeletionSweep = loop
	go func() {
		defer close(loop.done)
		s.sweepExpiredDeletions(ctx, processor)
		ticker := time.NewTicker(gdprDeletionSweepInterval)
		defer ticker.Stop()
		s.runGDPRDeletionSweep(ctx, processor, ticker.C)
	}()
	s.logger.Infof("GDPR expired-deletion sweep started (interval=%s)", gdprDeletionSweepInterval)
}

// runGDPRDeletionSweep runs one pass per tick until ctx is done.
func (s *Server) runGDPRDeletionSweep(ctx context.Context, processor expiredDeletionProcessor, tick <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			s.sweepExpiredDeletions(ctx, processor)
		}
	}
}

// sweepExpiredDeletions runs one pass. A failure is logged and the next tick
// retries what is still pending. The log lines carry counts only, never the
// subject of a request.
func (s *Server) sweepExpiredDeletions(ctx context.Context, processor expiredDeletionProcessor) {
	passCtx, cancel := context.WithTimeout(ctx, gdprDeletionPassTimeout)
	defer cancel()
	report, err := processor.ProcessExpiredDeletions(passCtx, time.Now())
	if err != nil {
		s.logger.WithError(err).Warn("gdpr: expired deletion request pass failed")
	}
	if report.Processed > 0 || report.Failed > 0 || report.FailedTenants > 0 {
		s.logger.Infof("Processed %d expired GDPR deletion request(s); %d failed and remain for review or retry; %d tenant(s) could not be listed",
			report.Processed, report.Failed, report.FailedTenants)
	}
}

// stopGDPRDeletionSweep stops the sweep and waits for it.
func (s *Server) stopGDPRDeletionSweep() {
	if s.gdprDeletionSweep == nil {
		return
	}
	s.gdprDeletionSweep.stop()
	<-s.gdprDeletionSweep.done
	s.gdprDeletionSweep = nil
}
