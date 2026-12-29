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

package service

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// fleetRegistryAuditor hands the fleet registry's mutations to the audit sink
// the facade was built with.
type fleetRegistryAuditor struct {
	sink orchestration.StoreAuditor
}

// newFleetRegistryAuditor returns the registry's auditor over sink. A nil sink
// yields a nil auditor, which the registry treats as auditing disabled.
func newFleetRegistryAuditor(sink orchestration.StoreAuditor) fleetregistry.Auditor {
	if sink == nil {
		return nil
	}
	return &fleetRegistryAuditor{sink: sink}
}

// RecordFleetNodeEvent implements fleetregistry.Auditor.
func (a *fleetRegistryAuditor) RecordFleetNodeEvent(ctx context.Context, event fleetregistry.AuditEvent) {
	a.sink.RecordStoreEvent(ctx, orchestration.StoreAuditEvent{
		TenantID:   event.TenantID,
		Resource:   event.Resource,
		ResourceID: event.ResourceID,
		Action:     event.Action,
		Success:    event.Success,
	})
}
