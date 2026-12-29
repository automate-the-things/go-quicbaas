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

package fleetregistry

import "context"

// Actions recorded on the audit trail for a fleet node record.
const (
	// AuditActionCreate records the creation of a record.
	AuditActionCreate = "create"

	// AuditActionUpdate records a modification to an existing record.
	AuditActionUpdate = "update"

	// AuditActionDelete records the removal of a record.
	AuditActionDelete = "delete"

	// AuditActionReregister records that an already-registered fleet node
	// registered again and had its record converged onto what it reported
	// (RefreshFleetNode). It is distinct from AuditActionUpdate because the
	// actor is the node itself, and because its refusals are the
	// identity-takeover trail an auditor reviews.
	AuditActionReregister = "reregister"
)

// AuditResourceFleetNode identifies a FleetNode record on an audit event.
const AuditResourceFleetNode = "orchestration_agent"

// AuditEvent describes one mutation of a fleet node record. It carries
// identifiers only, never record contents.
type AuditEvent struct {
	// TenantID owns the mutated record.
	TenantID string

	// Resource is AuditResourceFleetNode.
	Resource string

	// ResourceID is the fleet node ID; empty for a whole-tenant delete.
	ResourceID string

	// Action is one of the AuditAction* constants.
	Action string

	// Success reports whether the mutation was applied.
	Success bool
}

// Auditor receives the registry's mutation events. RecordFleetNodeEvent must
// not block the caller.
type Auditor interface {
	RecordFleetNodeEvent(ctx context.Context, event AuditEvent)
}

// config holds the registry's settings.
type config struct {
	auditor           Auditor
	controlPlaneNames func() ([]string, error)
}

// Option configures the fleet registry.
type Option func(*config)

// WithAuditor routes create, update, delete and re-registration events to
// auditor. Nil, the default, disables auditing.
func WithAuditor(auditor Auditor) Option {
	return func(c *config) { c.auditor = auditor }
}

// WithControlPlaneNames gives the registry the names on the control plane's
// certificate: a registration whose certificate carries one is refused
// (FleetNodeNameTakenError).
func WithControlPlaneNames(names func() ([]string, error)) Option {
	return func(c *config) { c.controlPlaneNames = names }
}

// newConfig applies opts.
func newConfig(opts ...Option) config {
	var cfg config
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}
