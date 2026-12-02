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
)

// startTenantCreationRecovery retries, in the background, the interrupted
// tenant creations the boot resume could not finish. A creation whose dead
// creator's claim was still live at boot is skipped then, and nothing else
// would finish it once that claim expires. The loop stops by itself once no
// creation is pending.
func (s *Server) startTenantCreationRecovery(mgr *iam.DefaultTenantManager) {
	// A re-initialised IAM replaces the loop rather than leaking it.
	s.stopTenantCreationRecovery()
	ctx, stop := context.WithCancel(context.Background())
	loop := &orchestrationSweeps{stop: stop, done: make(chan struct{})}
	s.tenantCreationRecovery = loop
	go func() {
		defer close(loop.done)
		ticker := time.NewTicker(iam.TenantCreationRecoveryInterval)
		defer ticker.Stop()
		mgr.RecoverInterruptedCreations(ctx, ticker.C, func(resumed []string, err error) {
			for _, id := range resumed {
				s.logger.Info("Interrupted tenant creation finished", "tenant", id)
			}
			if err != nil {
				s.logger.WithError(err).Warn("Interrupted tenant creations not finished; affected tenants refuse updates until a later pass finishes them or they are deleted")
			}
		})
	}()
}

// stopTenantCreationRecovery cancels the recovery loop and waits for it.
func (s *Server) stopTenantCreationRecovery() {
	if s.tenantCreationRecovery == nil {
		return
	}
	s.tenantCreationRecovery.stop()
	<-s.tenantCreationRecovery.done
	s.tenantCreationRecovery = nil
}
