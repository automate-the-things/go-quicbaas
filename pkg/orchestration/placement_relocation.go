// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// --- Destination admission ---------------------------------------------------

// FleetAdmissionUnregistered is a destination host with no fleet node
// registered on it: nothing there can take the work.
const FleetAdmissionUnregistered FleetAdmissionReason = "unregistered"

// FleetDestinationAdmission is the PlacementDestinationAdmission over the
// fleet registry and FleetAdmission: a host is admitted when any fleet node
// registered on it (PlacementHostIdentity of its endpoint) is admitted for one
// more job, counting the jobs the control plane already runs there.
type FleetDestinationAdmission struct {
	registry  FleetRegistry
	admission *FleetAdmission
	load      FleetLoadReporter
	now       func() time.Time
}

// ErrDestinationAdmissionIncomplete refuses an adapter missing an input.
var ErrDestinationAdmissionIncomplete = errors.New("placement: destination admission needs a fleet registry and a fleet admission")

// NewFleetDestinationAdmission returns the adapter. A nil load reporter
// counts no live jobs, so only the measured room and health decide.
func NewFleetDestinationAdmission(registry FleetRegistry, admission *FleetAdmission, load FleetLoadReporter) (*FleetDestinationAdmission, error) {
	if registry == nil || admission == nil {
		return nil, ErrDestinationAdmissionIncomplete
	}
	return &FleetDestinationAdmission{registry: registry, admission: admission, load: load, now: time.Now}, nil
}

// AdmitDestination implements PlacementDestinationAdmission. The refusal of
// a host with several nodes is the last node's refusal, after every node was
// asked.
func (d *FleetDestinationAdmission) AdmitDestination(ctx context.Context, tenantID, host, _ string) (*FleetNodeRefusal, error) {
	nodes, err := fleetNodesOnHost(ctx, d.registry, tenantID, host)
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return &FleetNodeRefusal{Host: host, Reason: FleetAdmissionUnregistered, Detail: "no fleet node is registered on the host"}, nil
	}
	var live map[string]int
	if d.load != nil {
		live = d.load.LiveJobsByHost()
	}
	now := d.now()
	var refusal *FleetNodeRefusal
	for _, node := range nodes {
		refusal = d.admission.Admit(node, FleetNodeLoad{Live: live[node.Host]}, now)
		if refusal == nil {
			return nil, nil
		}
	}
	return refusal, nil
}

// fleetNodesOnHost lists the tenant's fleet nodes whose endpoint is on host,
// ordered by id.
func fleetNodesOnHost(ctx context.Context, registry FleetRegistry, tenantID, host string) ([]*FleetNode, error) {
	all, err := registry.ListFleetNodes(ctx, tenantID, nil)
	if err != nil {
		return nil, fmt.Errorf("placement: list fleet nodes of tenant %q: %w", tenantID, err)
	}
	var nodes []*FleetNode
	for _, node := range all {
		if node != nil && PlacementHostIdentity(node.Host) == host {
			nodes = append(nodes, node)
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	return nodes, nil
}

// --- Relocator ---------------------------------------------------------------

// SessionSpawnCloser is the part of the agent service the relocator drives.
type SessionSpawnCloser interface {
	SpawnSession(ctx context.Context, req *SpawnSessionRequest) (*SpawnSessionResponse, error)
	CloseSession(ctx context.Context, req *CloseSessionRequest) (*CloseSessionResponse, error)
}

// SessionRelocator is the Relocator over the agent service: a move is a
// re-spawn of the session's recorded request pinned with strict host
// affinity to a fleet node on the destination, then a close of the session
// on the source. It adds no second routing path: the spawn goes through the
// service's own resolver and capacity gates.
//
// The new session is spawned before the old one is closed, so a spawn that
// fails leaves the work where it was. A close that fails closes the new
// session again, so one move never leaves the work running twice.
type SessionRelocator struct {
	sessions AgentStore
	registry FleetRegistry
	service  SessionSpawnCloser
}

// ErrSessionRelocatorIncomplete refuses a relocator missing an input.
var ErrSessionRelocatorIncomplete = errors.New("placement: session relocator needs a session store, a fleet registry and the agent service")

// NewSessionRelocator returns the relocator.
func NewSessionRelocator(sessions AgentStore, registry FleetRegistry, service SessionSpawnCloser) (*SessionRelocator, error) {
	if sessions == nil || registry == nil || service == nil {
		return nil, ErrSessionRelocatorIncomplete
	}
	return &SessionRelocator{sessions: sessions, registry: registry, service: service}, nil
}

// Relocate implements Relocator.
func (r *SessionRelocator) Relocate(ctx context.Context, move PlacementMove) error {
	record, err := r.sessions.GetSession(ctx, move.TenantID, move.WorkID)
	if err != nil {
		return fmt.Errorf("placement: relocate session %q: %w", move.WorkID, err)
	}
	switch {
	case record.TenantID != move.TenantID:
		return &PlacementRelocationRefusedError{WorkID: move.WorkID, Reason: "the session record names another tenant"}
	case record.Status == SessionStateClosed || record.Status == SessionStateError:
		return &PlacementRelocationRefusedError{WorkID: move.WorkID, Reason: "the session is no longer live"}
	case record.BackendLocal:
		return &PlacementRelocationRefusedError{WorkID: move.WorkID, Reason: "the session runs on the control plane, which no spec places"}
	case PlacementHostIdentity(record.HostAffinity) != move.SourceHost:
		return &PlacementRelocationRefusedError{WorkID: move.WorkID, Reason: fmt.Sprintf("the session is on %q, not the move's source %q", PlacementHostIdentity(record.HostAffinity), move.SourceHost)}
	}
	nodes, err := fleetNodesOnHost(ctx, r.registry, move.TenantID, move.DestinationHost)
	if err != nil {
		return err
	}
	if len(nodes) == 0 {
		return &PlacementRelocationRefusedError{WorkID: move.WorkID, Reason: fmt.Sprintf("no fleet node is registered on %q", move.DestinationHost)}
	}
	tenantCtx := ContextWithTenant(ctx, move.TenantID)
	var spawnErrs []string
	for _, node := range nodes {
		req := relocationSpawnRequest(record, node.Host)
		spawned, err := r.service.SpawnSession(tenantCtx, req)
		if err != nil {
			spawnErrs = append(spawnErrs, node.Host+": "+err.Error())
			continue
		}
		if _, err := r.service.CloseSession(tenantCtx, &CloseSessionRequest{SessionID: record.SessionID}); err != nil {
			if _, rollback := r.service.CloseSession(tenantCtx, &CloseSessionRequest{SessionID: spawned.SessionID}); rollback != nil {
				return fmt.Errorf("placement: relocate session %q: close of the source failed (%v) and the new session %q could not be closed: %w", move.WorkID, err, spawned.SessionID, rollback)
			}
			return fmt.Errorf("placement: relocate session %q: close of the source failed, the new session %q was closed again: %w", move.WorkID, spawned.SessionID, err)
		}
		return nil
	}
	return fmt.Errorf("placement: relocate session %q: no node on %q took the spawn: %s", move.WorkID, move.DestinationHost, strings.Join(spawnErrs, "; "))
}

// relocationSpawnRequest rebuilds the session's spawn request from its
// record, pinned strictly to endpoint. The account is replayed as recorded,
// as a resume replays it.
func relocationSpawnRequest(record *SessionRecord, endpoint string) *SpawnSessionRequest {
	clone := record.Clone()
	return &SpawnSessionRequest{
		Backend:            clone.Backend,
		ProjectID:          clone.ProjectID,
		JobID:              clone.JobID,
		Model:              clone.Model,
		SystemPrompt:       clone.SystemPrompt,
		PromptAppend:       clone.PromptAppend,
		MCPServers:         clone.MCPServers,
		Env:                clone.Env,
		WorkDir:            clone.WorkDir,
		SandboxMode:        clone.SandboxMode,
		ContainerImage:     clone.ContainerImage,
		Persistent:         clone.Persistent,
		ExtraArgs:          clone.ExtraArgs,
		Keep:               clone.Keep,
		TrustLevel:         clone.TrustLevel,
		HostAffinity:       endpoint,
		HostAffinityStrict: true,
		AccountID:          clone.AccountID,
		AccountAuto:        clone.AccountAuto,
		AccountStrategy:    clone.AccountStrategy,
		AccountAllow:       clone.AccountAllow,
		ExtraMounts:        clone.ExtraMounts,
	}
}

// PlacementRelocationRefusedError: the relocator refused a move it cannot
// carry out safely.
type PlacementRelocationRefusedError struct {
	WorkID string
	Reason string
}

// ErrPlacementRelocationRefused is the sentinel of PlacementRelocationRefusedError.
var ErrPlacementRelocationRefused = errors.New("placement: relocation refused")

func (e *PlacementRelocationRefusedError) Error() string {
	return fmt.Sprintf("placement: relocation of %q refused: %s", e.WorkID, e.Reason)
}
func (e *PlacementRelocationRefusedError) Unwrap() error { return ErrPlacementRelocationRefused }

// --- Reconciler sweep --------------------------------------------------------

// PlacementDriftSource reports one spec's drift (DriftReporter).
type PlacementDriftSource interface {
	ReportDrift(ctx context.Context, tenantID, name string) (*DriftReport, error)
}

// PlacementReconciler is the server-side sweep that carries specs out: for
// each tenant it lists, every spec with actuate set is reported and the
// report handed to the actuator. A spec without actuate is never reported
// here (drift is then the operator's to read). One spec's failure does not
// stop the sweep; the failures are returned joined.
//
// Every control-plane replica may run it: consent request ids are derived
// and created once, and actuation record ids collapse repeats, so two
// replicas sweeping together converge (placement design, open question 6).
type PlacementReconciler struct {
	specs    PlacementStore
	drift    PlacementDriftSource
	actuator *Actuator
	tenants  func(ctx context.Context) ([]string, error)
}

// ErrPlacementReconcilerIncomplete refuses a reconciler missing an input.
var ErrPlacementReconcilerIncomplete = errors.New("placement: reconciler needs a spec store, a drift source, an actuator and a tenant lister")

// NewPlacementReconciler returns the sweep.
func NewPlacementReconciler(specs PlacementStore, drift PlacementDriftSource, actuator *Actuator, tenants func(ctx context.Context) ([]string, error)) (*PlacementReconciler, error) {
	if specs == nil || drift == nil || actuator == nil || tenants == nil {
		return nil, ErrPlacementReconcilerIncomplete
	}
	return &PlacementReconciler{specs: specs, drift: drift, actuator: actuator, tenants: tenants}, nil
}

// Sweep runs one pass over every tenant and returns the records written.
func (r *PlacementReconciler) Sweep(ctx context.Context) ([]*ActuationRecord, error) {
	tenants, err := r.tenants(ctx)
	if err != nil {
		return nil, fmt.Errorf("placement: list tenants: %w", err)
	}
	var (
		records []*ActuationRecord
		errs    []error
	)
	for _, tenantID := range tenants {
		specs, err := r.specs.ListPlacements(ctx, tenantID)
		if err != nil {
			errs = append(errs, fmt.Errorf("placement: list specs of tenant %q: %w", tenantID, err))
			continue
		}
		for _, spec := range specs {
			if spec == nil || !spec.Actuate {
				continue
			}
			report, err := r.drift.ReportDrift(ctx, tenantID, spec.Name)
			if err != nil {
				errs = append(errs, fmt.Errorf("placement: drift of %q in tenant %q: %w", spec.Name, tenantID, err))
				continue
			}
			written, err := r.actuator.Actuate(ctx, report)
			records = append(records, written...)
			if err != nil {
				errs = append(errs, fmt.Errorf("placement: actuate %q in tenant %q: %w", spec.Name, tenantID, err))
			}
		}
	}
	return records, errors.Join(errs...)
}

// Run sweeps every interval until ctx ends, handing each pass's error to
// report (which may be nil).
func (r *PlacementReconciler) Run(ctx context.Context, interval time.Duration, report func(error)) {
	if interval <= 0 {
		interval = DefaultPlacementSweepInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := r.Sweep(ctx); err != nil && report != nil {
				report(err)
			}
		}
	}
}

// DefaultPlacementSweepInterval is the sweep interval when none is given.
const DefaultPlacementSweepInterval = time.Minute
