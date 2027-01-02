// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// ErrPlacementAdmissionRefused is the sentinel every placement admission
// refusal unwraps to.
var ErrPlacementAdmissionRefused = errors.New("placement admission: destination refused")

// PlacementAdmissionRefusedError is a destination host the fleet would not
// admit one more job onto. Refusals holds each of the host's nodes' refusal;
// Reason says why when there is no node refusal to give (no registered node,
// or the registry could not be read).
type PlacementAdmissionRefusedError struct {
	TenantID string
	Host     string
	Reason   string
	Refusals []FleetNodeRefusal
	Cause    error
}

// Error implements error.
func (e *PlacementAdmissionRefusedError) Error() string {
	parts := make([]string, 0, len(e.Refusals)+1)
	if e.Reason != "" {
		parts = append(parts, e.Reason)
	}
	for _, refusal := range e.Refusals {
		parts = append(parts, refusal.String())
	}
	msg := "placement admission: tenant " + e.TenantID + " host " + e.Host + " refused: " + strings.Join(parts, "; ")
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the sentinel and, when the registry failed, its error.
func (e *PlacementAdmissionRefusedError) Unwrap() []error {
	if e.Cause != nil {
		return []error{ErrPlacementAdmissionRefused, e.Cause}
	}
	return []error{ErrPlacementAdmissionRefused}
}

// FleetPlacementAdmission implements PlacementAdmission over the fleet
// registry, the live load and FleetAdmission: a host is admitted when one of
// the tenant's nodes on it would take one more job. Anything it cannot read
// is a refusal; it never admits on an assumption.
type FleetPlacementAdmission struct {
	registry  fleetregistry.FleetRegistry
	admission *FleetAdmission
	load      FleetLoadReporter
	now       func() time.Time
}

var _ PlacementAdmission = (*FleetPlacementAdmission)(nil)

// NewFleetPlacementAdmission returns the adapter; a nil registry, admission
// or load reporter is refused, and a nil now is time.Now.
func NewFleetPlacementAdmission(registry fleetregistry.FleetRegistry, admission *FleetAdmission, load FleetLoadReporter, now func() time.Time) (*FleetPlacementAdmission, error) {
	switch {
	case registry == nil:
		return nil, errors.New("placement admission: nil fleet registry")
	case admission == nil:
		return nil, errors.New("placement admission: nil fleet admission")
	case load == nil:
		return nil, errors.New("placement admission: nil load reporter")
	}
	if now == nil {
		now = time.Now
	}
	return &FleetPlacementAdmission{registry: registry, admission: admission, load: load, now: now}, nil
}

// AdmitPlacement admits host for tenantID when any of the tenant's
// registered nodes on host admits one more job at that node's live load. A
// destination is a host identity; a node's Host and the load's keys are the
// host:port its daemon is dialled on. Measured room is divided by profile,
// or by the fleet's current profile when it is nil.
func (a *FleetPlacementAdmission) AdmitPlacement(ctx context.Context, tenantID, host string, profile *FleetJobProfile) error {
	refused := &PlacementAdmissionRefusedError{TenantID: tenantID, Host: host}
	admission := a.admission
	if profile != nil {
		sized, err := NewFleetAdmission(a.admission.judge, *profile)
		if err != nil {
			refused.Reason, refused.Cause = "the role's resource profile is invalid", err
			return refused
		}
		admission = sized
	}
	if tenantID == "" || host == "" {
		refused.Reason = "no tenant or no host named"
		return refused
	}
	nodes, err := a.registry.ListFleetNodes(fleetTenantContext(ctx, tenantID), tenantID, nil)
	if err != nil {
		refused.Reason, refused.Cause = "fleet registry unreadable", err
		return refused
	}
	live := a.load.LiveJobsByHost()
	now := a.now()
	identity := PlacementHostIdentity(host)
	onHost := 0
	for _, node := range nodes {
		// The registry is tenant-scoped; a node of another tenant is never
		// a destination, however it came back.
		if node == nil || PlacementHostIdentity(node.Host) != identity || node.TenantID != tenantID {
			continue
		}
		onHost++
		refusal := admission.Admit(node, FleetNodeLoad{Live: live[node.Host]}, now)
		if refusal == nil {
			return nil
		}
		refused.Refusals = append(refused.Refusals, *refusal)
	}
	if onHost == 0 {
		refused.Reason = "no registered node"
	}
	return refused
}
