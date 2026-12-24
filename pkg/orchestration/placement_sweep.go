// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"fmt"
)

// PlacementDriftSource reports one spec's drift; *DriftReporter is one.
type PlacementDriftSource interface {
	ReportDrift(ctx context.Context, tenantID, name string) (*DriftReport, error)
}

// PlacementActuation acts on a drift report; *PlacementActuator is one.
type PlacementActuation interface {
	Actuate(ctx context.Context, report *DriftReport) (*ActuationResult, error)
}

var (
	_ PlacementDriftSource = (*DriftReporter)(nil)
	_ PlacementActuation   = (*PlacementActuator)(nil)
)

// PlacementSpecSweep is what one sweep did with one spec.
type PlacementSpecSweep struct {
	Spec string `json:"spec"`
	// Unobserved is a spec whose role's work the work source does not
	// observe: nothing to compare, so nothing was acted on.
	Unobserved bool `json:"unobserved,omitempty"`
	// Clean is a spec with no drift: nothing was acted on.
	Clean bool `json:"clean,omitempty"`
	// ReportOnly is a spec whose drift was found but which is declared
	// without Actuate: the drift is reported and nothing was acted on.
	ReportOnly bool             `json:"report_only,omitempty"`
	Report     *DriftReport     `json:"report,omitempty"`
	Result     *ActuationResult `json:"result,omitempty"`
	// Err is the spec's drift or actuation error, if any.
	Err error `json:"-"`
}

// PlacementSweepResult is what one SweepTenant call did.
type PlacementSweepResult struct {
	TenantID string `json:"tenant_id"`
	// NotLeader is a sweep that did nothing because this process is not the
	// scheduler leader (owner ruling R15).
	NotLeader bool `json:"not_leader,omitempty"`
	// Specs are the per-spec outcomes, in spec name order.
	Specs []PlacementSpecSweep `json:"specs,omitempty"`
}

// PlacementSweep runs drift and actuation over a tenant's placement specs.
// It runs only on the scheduler leader (owner ruling R15); tenant
// enumeration and scheduling are the hosting's concern.
type PlacementSweep struct {
	specs    PlacementStore
	drift    PlacementDriftSource
	actuator PlacementActuation
	leader   func() bool
}

// NewPlacementSweep returns a sweep; any nil argument is refused.
func NewPlacementSweep(specs PlacementStore, drift PlacementDriftSource, actuator PlacementActuation, leader func() bool) (*PlacementSweep, error) {
	switch {
	case specs == nil:
		return nil, errors.New("placement sweep: nil spec store")
	case drift == nil:
		return nil, errors.New("placement sweep: nil drift source")
	case actuator == nil:
		return nil, errors.New("placement sweep: nil actuator")
	case leader == nil:
		return nil, errors.New("placement sweep: nil leader check")
	}
	return &PlacementSweep{specs: specs, drift: drift, actuator: actuator, leader: leader}, nil
}

// SweepTenant reports each of tenantID's specs' drift and actuates every
// report with findings of a spec declared with Actuate; drift on a spec
// declared without it is recorded as report-only and never actuated,
// whatever the drift source's disposition. Off the leader it does nothing. A list error fails
// the sweep; a spec whose role is unobserved is counted and skipped; any
// other per-spec error is collected, naming the spec, and the remaining
// specs still run. The result is returned alongside a joined error.
func (s *PlacementSweep) SweepTenant(ctx context.Context, tenantID string) (*PlacementSweepResult, error) {
	if tenantID == "" {
		return nil, errors.New("placement sweep: no tenant named")
	}
	result := &PlacementSweepResult{TenantID: tenantID}
	if !s.leader() {
		result.NotLeader = true
		return result, nil
	}
	specs, err := s.specs.ListPlacements(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("placement sweep: list specs of tenant %s: %w", tenantID, err)
	}
	var errs []error
	for _, spec := range specs {
		if spec == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		outcome := s.sweepSpec(ctx, tenantID, spec)
		if outcome.Err != nil {
			errs = append(errs, outcome.Err)
		}
		result.Specs = append(result.Specs, outcome)
	}
	return result, errors.Join(errs...)
}

func (s *PlacementSweep) sweepSpec(ctx context.Context, tenantID string, spec *PlacementSpec) PlacementSpecSweep {
	name := spec.Name
	outcome := PlacementSpecSweep{Spec: name}
	report, err := s.drift.ReportDrift(ctx, tenantID, name)
	if err != nil {
		var unobserved *PlacementRoleUnobservedError
		if errors.As(err, &unobserved) || errors.Is(err, ErrPlacementRoleUnobserved) {
			outcome.Unobserved = true
			return outcome
		}
		outcome.Err = fmt.Errorf("placement sweep: drift of spec %q: %w", name, err)
		return outcome
	}
	if report == nil {
		outcome.Err = fmt.Errorf("placement sweep: drift of spec %q: no report", name)
		return outcome
	}
	outcome.Report = report
	if report.Clean() {
		outcome.Clean = true
		return outcome
	}
	if !spec.Actuate {
		outcome.ReportOnly = true
		return outcome
	}
	acted, err := s.actuator.Actuate(ctx, report)
	if err != nil {
		outcome.Err = fmt.Errorf("placement sweep: actuate spec %q: %w", name, err)
		return outcome
	}
	outcome.Result = acted
	return outcome
}
