// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrActuationRefused is returned when the actuator refuses a report: a nil
// or tenantless report, one that does not name its spec, or one whose
// disposition is unclassified or unknown.
var ErrActuationRefused = errors.New("placement actuation: report refused")

// PlacementMove is one move the actuator orders: work WorkID of role Role
// leaves FromHost for ToHost, under spec SpecName at SpecGeneration.
type PlacementMove struct {
	TenantID       string `json:"tenant_id"`
	SpecName       string `json:"spec_name"`
	SpecGeneration uint64 `json:"spec_generation"`
	Role           string `json:"role"`
	WorkID         string `json:"work_id"`
	FromHost       string `json:"from_host"`
	ToHost         string `json:"to_host"`
}

func (m PlacementMove) String() string {
	return fmt.Sprintf("%s/%s@%d %s %q %s -> %s", m.TenantID, m.SpecName, m.SpecGeneration, m.Role, m.WorkID, m.FromHost, m.ToHost)
}

// Relocator moves one piece of work. It is a port: how a session leaves a
// host is the implementation's concern (OrderRelocator). It returns nil only when the work has moved. It does
// not record anything; the actuator records every move it orders.
type Relocator interface {
	Relocate(ctx context.Context, move PlacementMove) error
}

// PlacementAdmission checks a destination before a move is ordered, for work
// of the given resource profile (nil is the fleet's default). A nil error
// admits; any error is a refusal, and its text is recorded.
type PlacementAdmission interface {
	AdmitPlacement(ctx context.Context, tenantID, host string, profile *FleetJobProfile) error
}

// ActuationResult is what one Actuate call did with a report.
type ActuationResult struct {
	TenantID    string               `json:"tenant_id"`
	Spec        string               `json:"spec"`
	Role        string               `json:"role"`
	Generation  uint64               `json:"generation"`
	Disposition PlacementDisposition `json:"disposition"`
	// Relocated, Failed and AdmissionRefused are the records the actuator
	// wrote (or found already written) for the moves it ordered.
	Relocated        []*ActuationRecord `json:"relocated,omitempty"`
	Failed           []*ActuationRecord `json:"failed,omitempty"`
	AdmissionRefused []*ActuationRecord `json:"admission_refused,omitempty"`
	// AwaitingConsent are the consent requests raised (or found) for moves
	// that need a person; none of them was moved.
	AwaitingConsent []*PlacementConsentRequest `json:"awaiting_consent,omitempty"`
	// Unactionable are findings with nothing to move: no candidate host, an
	// operator decision, or a relocation that names no work.
	Unactionable []DriftFinding `json:"unactionable,omitempty"`
	// Causes holds, by record id, the raw error behind each Failed and
	// AdmissionRefused record, for the in-process caller to log. It is never
	// stored or served: a record's Detail carries only actuationDetail's
	// tenant-safe reason.
	Causes map[string]error `json:"-"`
}

// PlacementActuator turns a drift report into moves. It consumes the report
// and never re-derives it. Forbidden does nothing; unclassified is refused;
// automatic moves are admission-checked and ordered through the Relocator,
// and every move ordered is recorded. An automatic relocation goes only to
// the finding's first destination (Remedy.Destinations[0]), the only one
// admission-checked: a refused first destination is recorded as
// ActuationAdmissionRefused and no other destination is tried. Every other
// move raises a consent
// request and stops there. Until the custody seam lands (open question 8)
// a move that needs consent is never relocated, even when granted.
type PlacementActuator struct {
	ledger    ActuationLedger
	consent   ConsentLedger
	admission PlacementAdmission
	relocator Relocator
	now       func() time.Time
}

// NewPlacementActuator returns an actuator over its four ports; any nil port
// is refused.
func NewPlacementActuator(ledger ActuationLedger, consent ConsentLedger, admission PlacementAdmission, relocator Relocator) (*PlacementActuator, error) {
	switch {
	case ledger == nil:
		return nil, errors.New("placement actuator: nil actuation ledger")
	case consent == nil:
		return nil, errors.New("placement actuator: nil consent ledger")
	case admission == nil:
		return nil, errors.New("placement actuator: nil admission")
	case relocator == nil:
		return nil, errors.New("placement actuator: nil relocator")
	}
	return &PlacementActuator{
		ledger: ledger, consent: consent, admission: admission, relocator: relocator,
		now: func() time.Time { return time.Now().UTC() },
	}, nil
}

// Actuate acts on report. A ledger error (actuation or consent) fails the
// whole call: nothing is ever assumed permitted, and a move whose record
// cannot be written is reported by name. A Relocator error or an admission
// refusal does not fail the call; it is recorded and the next finding runs.
// For an automatic relocation only the finding's first destination
// (Remedy.Destinations[0]) is tried and admission-checked; when it is
// refused the move is recorded as ActuationAdmissionRefused and no other
// destination is tried.
func (a *PlacementActuator) Actuate(ctx context.Context, report *DriftReport) (*ActuationResult, error) {
	if report == nil {
		return nil, fmt.Errorf("%w: nil report", ErrActuationRefused)
	}
	if report.TenantID == "" {
		return nil, fmt.Errorf("%w: report names no tenant", ErrActuationRefused)
	}
	result := &ActuationResult{
		TenantID: report.TenantID, Spec: report.Spec, Role: report.Role,
		Generation: report.Generation, Disposition: report.Disposition,
	}
	switch report.Disposition {
	case PlacementForbidden:
		return result, nil
	case PlacementAutomatic, PlacementNeedsConsent:
	case PlacementUnclassified:
		return nil, fmt.Errorf("%w: role %q of spec %q is unclassified", ErrActuationRefused, report.Role, report.Spec)
	default:
		return nil, fmt.Errorf("%w: unknown disposition %q", ErrActuationRefused, report.Disposition)
	}
	if report.Spec == "" || report.Role == "" || report.Generation == 0 {
		return nil, fmt.Errorf("%w: report does not name its spec, role and generation", ErrActuationRefused)
	}

	for _, finding := range report.Findings {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		from := finding.Remedy.From
		if from == "" {
			from = finding.Host
		}
		if finding.Remedy.Action != DriftRemedyRelocate || finding.WorkID == "" || from == "" || len(finding.Remedy.Destinations) == 0 {
			result.Unactionable = append(result.Unactionable, finding)
			continue
		}
		if report.Disposition == PlacementNeedsConsent {
			req, err := a.consent.Raise(ctx, report.TenantID, ConsentMove{
				SpecName: report.Spec, SpecGeneration: report.Generation,
				Class: report.Role, WorkID: finding.WorkID, SourceHost: from,
			})
			if err != nil {
				return nil, fmt.Errorf("placement actuation: raise consent for %q on %s: %w", finding.WorkID, from, err)
			}
			result.AwaitingConsent = append(result.AwaitingConsent, req)
			continue
		}
		move := PlacementMove{
			TenantID: report.TenantID, SpecName: report.Spec, SpecGeneration: report.Generation,
			Role: report.Role, WorkID: finding.WorkID, FromHost: from, ToHost: finding.Remedy.Destinations[0],
		}
		if err := a.order(ctx, result, move, finding.Kind, report.Profile); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// order admission-checks move, relocates it when admitted, and records the
// outcome either way.
func (a *PlacementActuator) order(ctx context.Context, result *ActuationResult, move PlacementMove, kind DriftFindingKind, profile *FleetJobProfile) error {
	rec := ActuationRecord{
		TenantID: move.TenantID, SpecName: move.SpecName, SpecGeneration: move.SpecGeneration,
		Role: move.Role, WorkID: move.WorkID, FromHost: move.FromHost, ToHost: move.ToHost,
		FindingKind: kind, OrderedAt: a.now(),
	}
	var cause error
	if err := a.admission.AdmitPlacement(ctx, move.TenantID, move.ToHost, profile); err != nil {
		rec.Outcome, cause = ActuationAdmissionRefused, err
	} else if err := a.relocator.Relocate(ctx, move); err != nil {
		rec.Outcome, cause = ActuationFailed, err
	} else {
		rec.Outcome = ActuationRelocated
	}
	rec.Detail = actuationDetail(rec.Outcome, cause)
	stored, _, err := a.ledger.Record(ctx, rec)
	if err != nil {
		return fmt.Errorf("placement actuation: move %s was %s but its record was not written: %w", move, rec.Outcome, errors.Join(err, cause))
	}
	if cause != nil {
		if result.Causes == nil {
			result.Causes = make(map[string]error)
		}
		result.Causes[stored.ID] = cause
	}
	switch stored.Outcome {
	case ActuationRelocated:
		result.Relocated = append(result.Relocated, stored)
	case ActuationFailed:
		result.Failed = append(result.Failed, stored)
	default:
		result.AdmissionRefused = append(result.AdmissionRefused, stored)
	}
	return nil
}

// actuationDetail is the Detail stored for a move's outcome. It is served to
// every placement:read caller of the tenant, so it never carries raw error
// text, which can name internal hosts, keys or paths: an admission refusal
// keeps the destination's own refusal reasons (its nodes and their limits,
// never the registry's cause), and any other failure is a fixed reason. The
// raw error stays in ActuationResult.Causes.
func actuationDetail(outcome ActuationOutcome, cause error) string {
	if cause == nil {
		return ""
	}
	if outcome == ActuationAdmissionRefused {
		var refused *PlacementAdmissionRefusedError
		if errors.As(cause, &refused) {
			public := *refused
			public.Cause = nil
			return public.Error()
		}
		return "placement admission refused the destination"
	}
	return "relocation failed"
}
