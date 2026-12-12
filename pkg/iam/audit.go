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

package iam

import (
	"context"
	"time"
)

// AuditLogger manages audit logging operations.
type AuditLogger interface {
	// Log synchronously logs an audit event
	Log(ctx context.Context, event *AuditEvent) error

	// LogAsync asynchronously logs an audit event (non-blocking for hot paths)
	LogAsync(event *AuditEvent)

	// Query retrieves audit events matching the filter
	Query(ctx context.Context, filter *AuditFilter) ([]*AuditEvent, int, error)

	// GetEvent retrieves a specific audit event
	GetEvent(ctx context.Context, tenantID, eventID string) (*AuditEvent, error)

	// DeleteOlderThan deletes audit events older than the specified time
	DeleteOlderThan(ctx context.Context, tenantID string, before time.Time) (int, error)

	// Close releases the logger's resources
	Close() error
}
