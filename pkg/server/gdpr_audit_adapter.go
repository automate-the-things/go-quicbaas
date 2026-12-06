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
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// gdprAuditAdapter is the GDPR manager's audit sink: it turns each GDPR
// event (consent changes, export and deletion requests, every erasure that
// completes or fails) into an iam.AuditEvent on the given logger, which in
// the server is the node's audit chain.
type gdprAuditAdapter struct {
	logger iam.AuditLogger
}

var _ iam.GDPRAuditLogger = gdprAuditAdapter{}

// LogGDPREvent emits one audit event. userID is the account that acted on
// the request; details ride in the event's details.
func (a gdprAuditAdapter) LogGDPREvent(ctx context.Context, tenantID, userID, action string, details map[string]interface{}) error {
	outcome := iam.AuditOutcomeSuccess
	if strings.HasSuffix(action, ".failed") || strings.HasSuffix(action, ".refused") {
		outcome = iam.AuditOutcomeFailure
	}
	return a.logger.Log(ctx, &iam.AuditEvent{
		TenantID:  tenantID,
		EventType: iam.AuditEventUserManagement,
		Category:  iam.AuditCategoryAdministration,
		Actor:     &iam.AuditActor{UserID: userID},
		Action:    action,
		Outcome:   outcome,
		Details:   details,
	})
}
