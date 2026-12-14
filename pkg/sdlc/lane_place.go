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

package sdlc

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// LanePlaceWorkflow is the JobLease workflow that serializes lane placement
// on one host (SF-PL-03). The lease's ref is the host's
// orchestration.PlacementHostIdentity.
const LanePlaceWorkflow = "lane-place"

// LanePlaceReason names why a host did not take a lane.
type LanePlaceReason string

// The reasons a host is refused (SF-PL-02, SF-PL-03, SF-PL-05).
const (
	// LanePlaceUnprepared: the host's appraisal failed or could not run
	// (SF-PL-05).
	LanePlaceUnprepared LanePlaceReason = "unprepared"
	// LanePlaceDiskFull: FleetAdmission refused the host as disk exhausted
	// (SF-PL-05).
	LanePlaceDiskFull LanePlaceReason = "disk_full"
	// LanePlaceExcluded: an operator excluded the host (SF-PL-05).
	LanePlaceExcluded LanePlaceReason = "excluded"
	// LanePlaceNoRoom: FleetAdmission refused the host, or the fleet's slots
	// are all taken (SF-PL-02).
	LanePlaceNoRoom LanePlaceReason = "no_room"
	// LanePlaceHeld: another placement decision holds the host's lease
	// (SF-PL-03).
	LanePlaceHeld LanePlaceReason = "held"
)

// LanePlacePolicy is the placer's configuration. It has no defaults: every
// value comes from configuration and Validate refuses a missing one.
type LanePlacePolicy struct {
	// StaleAfter bounds the age of a host sample that counts as a new
	// measurement for readmitting parked lanes (SF-PL-04).
	StaleAfter time.Duration
	// SlotHold is how long a placed lane counts against its host even when
	// a newer sample arrives, while the lane is still starting (SF-PL-03).
	SlotHold time.Duration
	// ReservationTTL is how long a placement's reservation lives; after it
	// the lane no longer counts against its host (SF-PL-03).
	ReservationTTL time.Duration
	// ExcludedHosts are host identities an operator excluded (SF-PL-05).
	ExcludedHosts []string
	// Health is the thresholds the caller builds the FleetAdmission's
	// judge from (NewFleetHealthJudge); the disk ceiling is among them.
	Health orchestration.FleetHealthThresholds
}

// Validate refuses a policy with a zero or negative duration, a blank
// excluded host or invalid health thresholds.
func (p LanePlacePolicy) Validate() error {
	durations := []struct {
		field string
		value time.Duration
	}{
		{"stale_after", p.StaleAfter},
		{"slot_hold", p.SlotHold},
		{"reservation_ttl", p.ReservationTTL},
	}
	for _, d := range durations {
		if d.value <= 0 {
			return &InvalidInputError{Field: "lane_place." + d.field, Message: "must be positive"}
		}
	}
	for _, host := range p.ExcludedHosts {
		if strings.TrimSpace(host) == "" {
			return &InvalidInputError{Field: "lane_place.excluded_hosts", Message: "must not hold a blank host"}
		}
	}
	if err := p.Health.Validate(); err != nil {
		return &InvalidInputError{Field: "lane_place.health", Message: err.Error()}
	}
	return nil
}

// HostEvidenceSource returns the attestation evidence of one host, which
// the placer hands to the HostAppraiser (SF-PL-05).
type HostEvidenceSource interface {
	HostEvidence(ctx context.Context, tenantID, host string) (*orchestration.HostEvidence, error)
}

// LanePlacerDeps are the fleet services the placer reads. All are required.
type LanePlacerDeps struct {
	Inventory *orchestration.FleetInventory
	Registry  orchestration.FleetRegistry
	Capacity  orchestration.FleetCapacityReader
	// Admission is built by the caller: NewDefaultFleetAdmission, or
	// NewFleetAdmission over NewFleetHealthJudge(policy.Health).
	Admission *orchestration.FleetAdmission
	Appraiser orchestration.HostAppraiser
	Evidence  HostEvidenceSource
	Load      orchestration.FleetLoadReporter
	Leases    orchestration.JobLeaseStore
}

// LaneHostMeasure is one host's measurement (SF-PL-01).
type LaneHostMeasure struct {
	Host    string
	NodeIDs []string
	Nodes   []*orchestration.FleetNode
	// Live is the jobs live on the host's nodes, from every project.
	Live int
	// PlacedSinceSample is the lanes placed on the host that its latest
	// sample does not show yet (SF-PL-03).
	PlacedSinceSample int
	// SampledAt is the newest sample's CollectedAt over the host's nodes.
	SampledAt time.Time
}

// LanePlaceRefusal is one host that did not take the lane. Host is empty
// for a fleet-wide refusal.
type LanePlaceRefusal struct {
	Host   string
	NodeID string
	Reason LanePlaceReason
	Detail string
}

// LanePlacement is the outcome of one placement: a host and node, or a
// parked lane with the refusals that parked it.
type LanePlacement struct {
	Lane      string
	Host      string
	NodeID    string
	Parked    bool
	PlacedAt  time.Time
	ExpiresAt time.Time
	Refusals  []LanePlaceRefusal
}

type laneReservation struct {
	host     string
	nodeID   string
	placedAt time.Time
}

type parkedLane struct {
	since     time.Time
	sampledAt map[string]time.Time
}

type laneKey struct{ tenantID, lane string }

// LanePlacer places lanes on build hosts over the fleet inventory and
// admission (SF-PL-01..05). Reservations and parked lanes live in the
// placer only.
type LanePlacer struct {
	policy   LanePlacePolicy
	deps     LanePlacerDeps
	excluded map[string]struct{}
	now      func() time.Time

	mu           sync.Mutex
	reservations map[laneKey]laneReservation
	parked       map[laneKey]parkedLane
}

// NewLanePlacer validates the policy and dependencies.
func NewLanePlacer(policy LanePlacePolicy, deps LanePlacerDeps) (*LanePlacer, error) {
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	missing := []struct {
		field string
		nil   bool
	}{
		{"inventory", deps.Inventory == nil},
		{"registry", deps.Registry == nil},
		{"capacity", deps.Capacity == nil},
		{"admission", deps.Admission == nil},
		{"appraiser", deps.Appraiser == nil},
		{"evidence", deps.Evidence == nil},
		{"load", deps.Load == nil},
		{"leases", deps.Leases == nil},
	}
	for _, m := range missing {
		if m.nil {
			return nil, &InvalidInputError{Field: "lane_place." + m.field, Message: "is required"}
		}
	}
	excluded := make(map[string]struct{}, len(policy.ExcludedHosts))
	for _, host := range policy.ExcludedHosts {
		excluded[orchestration.PlacementHostIdentity(host)] = struct{}{}
	}
	return &LanePlacer{
		policy:       policy,
		deps:         deps,
		excluded:     excluded,
		now:          time.Now,
		reservations: map[laneKey]laneReservation{},
		parked:       map[laneKey]parkedLane{},
	}, nil
}

// Measure returns one entry per host of the tenant's fleet (SF-PL-01).
func (p *LanePlacer) Measure(ctx context.Context, tenantID string) ([]LaneHostMeasure, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.measureLocked(ctx, tenantID, p.now())
}

func (p *LanePlacer) measureLocked(ctx context.Context, tenantID string, now time.Time) ([]LaneHostMeasure, error) {
	if strings.TrimSpace(tenantID) == "" {
		return nil, &InvalidInputError{Field: "tenant_id", Message: "is required"}
	}
	p.expireLocked(now)
	hosts, err := p.deps.Inventory.PlacementHosts(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("lane place: measure hosts: %w", err)
	}
	nodes, err := p.deps.Registry.ListFleetNodes(ctx, tenantID, nil)
	if err != nil {
		return nil, fmt.Errorf("lane place: list fleet nodes: %w", err)
	}
	byID := make(map[string]*orchestration.FleetNode, len(nodes))
	for _, node := range nodes {
		if node != nil {
			byID[node.ID] = node
		}
	}
	live := p.deps.Load.LiveJobsByHost()
	out := make([]LaneHostMeasure, 0, len(hosts))
	for _, host := range hosts {
		m := LaneHostMeasure{Host: host.Host, NodeIDs: host.NodeIDs}
		for _, id := range host.NodeIDs {
			node, ok := byID[id]
			if !ok {
				continue
			}
			m.Nodes = append(m.Nodes, node)
			load := p.nodeLoadLocked(tenantID, node, live, now)
			m.Live += load.Live
			m.PlacedSinceSample += load.PlacedSinceSample
			if node.HostMetrics != nil && node.HostMetrics.CollectedAt.After(m.SampledAt) {
				m.SampledAt = node.HostMetrics.CollectedAt
			}
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out, nil
}

// nodeLoadLocked is the node's live jobs and the lanes placed on it that
// its sample does not show yet. A placement counts until a sample newer
// than it arrives after the slot hold, and never past its reservation TTL
// (SF-PL-03).
func (p *LanePlacer) nodeLoadLocked(tenantID string, node *orchestration.FleetNode, live map[string]int, now time.Time) orchestration.FleetNodeLoad {
	load := orchestration.FleetNodeLoad{Live: live[node.Host]}
	var sampled time.Time
	if node.HostMetrics != nil {
		sampled = node.HostMetrics.CollectedAt
	}
	for key, r := range p.reservations {
		if key.tenantID != tenantID || r.nodeID != node.ID {
			continue
		}
		age := now.Sub(r.placedAt)
		if age >= p.policy.ReservationTTL {
			continue
		}
		if age < p.policy.SlotHold || !sampled.After(r.placedAt) {
			load.PlacedSinceSample++
		}
	}
	return load
}

func (p *LanePlacer) expireLocked(now time.Time) {
	for key, r := range p.reservations {
		if now.Sub(r.placedAt) >= p.policy.ReservationTTL {
			delete(p.reservations, key)
		}
	}
}

// Place puts lane on the eligible host with the most measured room less
// the lanes placed since its sample, ties by host name (SF-PL-02). A lane
// no host takes is parked (SF-PL-04). A lane with a live reservation gets
// that reservation back.
func (p *LanePlacer) Place(ctx context.Context, tenantID, lane string) (LanePlacement, error) {
	if strings.TrimSpace(lane) == "" {
		return LanePlacement{}, &InvalidInputError{Field: "lane", Message: "is required"}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.placeLocked(ctx, tenantID, lane, p.now())
}

type laneCandidate struct {
	host     LaneHostMeasure
	node     *orchestration.FleetNode
	identity string
	room     int
}

func (p *LanePlacer) placeLocked(ctx context.Context, tenantID, lane string, now time.Time) (LanePlacement, error) {
	hosts, err := p.measureLocked(ctx, tenantID, now)
	if err != nil {
		return LanePlacement{}, err
	}
	key := laneKey{tenantID: tenantID, lane: lane}
	if r, ok := p.reservations[key]; ok {
		return p.placement(lane, r), nil
	}

	// The fleet axis: when the capacity is known, the fleet's slots bound
	// the live jobs plus the lanes placed since the samples (SF-PL-02).
	capacity, err := p.deps.Capacity.FleetCapacity(ctx, now)
	if err != nil {
		return LanePlacement{}, fmt.Errorf("lane place: fleet capacity: %w", err)
	}
	if capacity.Known() {
		used := 0
		for _, h := range hosts {
			used += h.Live + h.PlacedSinceSample
		}
		if used >= capacity.Slots {
			refusal := LanePlaceRefusal{
				Reason: LanePlaceNoRoom,
				Detail: fmt.Sprintf("fleet slots %d of %d in use (%s)", used, capacity.Slots, capacity.Source),
			}
			return p.parkLocked(key, hosts, now, []LanePlaceRefusal{refusal}), nil
		}
	}

	live := p.deps.Load.LiveJobsByHost()
	var refusals []LanePlaceRefusal
	var candidates []laneCandidate
	for _, host := range hosts {
		identity := orchestration.PlacementHostIdentity(host.Host)
		if _, ok := p.excluded[identity]; ok {
			refusals = append(refusals, LanePlaceRefusal{Host: host.Host, Reason: LanePlaceExcluded, Detail: "excluded by the operator"})
			continue
		}
		admitted, hostRefusals := p.admitHostLocked(tenantID, host, live, now)
		refusals = append(refusals, hostRefusals...)
		if len(admitted) == 0 {
			continue
		}
		if refusal := p.appraise(ctx, tenantID, host.Host); refusal != nil {
			refusals = append(refusals, *refusal)
			continue
		}
		for _, node := range admitted {
			load := p.nodeLoadLocked(tenantID, node, live, now)
			candidates = append(candidates, laneCandidate{
				host:     host,
				node:     node,
				identity: identity,
				room:     p.deps.Admission.MeasuredRoom(node.HostMetrics) - load.PlacedSinceSample,
			})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.room != b.room {
			return a.room > b.room
		}
		if a.host.Host != b.host.Host {
			return a.host.Host < b.host.Host
		}
		return a.node.ID < b.node.ID
	})

	for _, c := range candidates {
		placement, refusal, err := p.reserveLocked(ctx, tenantID, lane, c, now)
		if err != nil {
			return LanePlacement{}, err
		}
		if refusal != nil {
			refusals = append(refusals, *refusal)
			continue
		}
		placement.Refusals = refusals
		delete(p.parked, key)
		return placement, nil
	}
	return p.parkLocked(key, hosts, now, refusals), nil
}

// admitHostLocked runs every node of the host through FleetAdmission. A
// disk-exhausted health verdict is the disk_full refusal (SF-PL-05); any
// other refusal is no_room (SF-PL-02).
func (p *LanePlacer) admitHostLocked(tenantID string, host LaneHostMeasure, live map[string]int, now time.Time) ([]*orchestration.FleetNode, []LanePlaceRefusal) {
	var admitted []*orchestration.FleetNode
	var refusals []LanePlaceRefusal
	for _, node := range host.Nodes {
		refusal := p.deps.Admission.Admit(node, p.nodeLoadLocked(tenantID, node, live, now), now)
		if refusal == nil {
			admitted = append(admitted, node)
			continue
		}
		refusals = append(refusals, admissionRefusal(host.Host, refusal))
	}
	return admitted, refusals
}

func admissionRefusal(host string, refusal *orchestration.FleetNodeRefusal) LanePlaceRefusal {
	reason := LanePlaceNoRoom
	if refusal.Health == orchestration.FleetNodeHealthDiskExhausted {
		reason = LanePlaceDiskFull
	}
	return LanePlaceRefusal{Host: host, NodeID: refusal.NodeID, Reason: reason, Detail: refusal.String()}
}

// appraise refuses a host whose evidence cannot be read or appraised, or
// whose appraisal is not verified (SF-PL-05).
func (p *LanePlacer) appraise(ctx context.Context, tenantID, host string) *LanePlaceRefusal {
	refuse := func(detail string) *LanePlaceRefusal {
		return &LanePlaceRefusal{Host: host, Reason: LanePlaceUnprepared, Detail: detail}
	}
	evidence, err := p.deps.Evidence.HostEvidence(ctx, tenantID, host)
	if err != nil {
		return refuse("host evidence: " + err.Error())
	}
	appraisal, err := p.deps.Appraiser.AppraiseHost(ctx, evidence)
	if err != nil {
		return refuse("host appraisal: " + err.Error())
	}
	if appraisal == nil || !appraisal.Verified {
		return refuse("host appraisal not verified")
	}
	return nil
}

// reserveLocked takes the host's placement lease, admits the node again on
// a fresh registry read with the reservations held now, records the
// reservation and releases the lease (SF-PL-03). A lease another decision
// holds is the held refusal.
func (p *LanePlacer) reserveLocked(ctx context.Context, tenantID, lane string, c laneCandidate, now time.Time) (LanePlacement, *LanePlaceRefusal, error) {
	lease := &orchestration.JobLease{
		TenantID:   tenantID,
		Workflow:   LanePlaceWorkflow,
		Ref:        c.identity,
		JobID:      lane,
		Generation: 1,
	}
	if err := p.deps.Leases.Acquire(ctx, lease); err != nil {
		var taken *orchestration.JobLeaseTakenError
		if errors.As(err, &taken) {
			return LanePlacement{}, &LanePlaceRefusal{
				Host:   c.host.Host,
				NodeID: c.node.ID,
				Reason: LanePlaceHeld,
				Detail: "placement on this host is held by " + taken.HeldByJobID,
			}, nil
		}
		return LanePlacement{}, nil, fmt.Errorf("lane place: host lease: %w", err)
	}
	defer func() { _ = p.deps.Leases.Release(context.WithoutCancel(ctx), lease) }()

	node, err := p.deps.Registry.GetFleetNode(ctx, tenantID, c.node.ID)
	if err != nil {
		return LanePlacement{}, nil, fmt.Errorf("lane place: read fleet node: %w", err)
	}
	load := p.nodeLoadLocked(tenantID, node, p.deps.Load.LiveJobsByHost(), now)
	if refusal := p.deps.Admission.Admit(node, load, now); refusal != nil {
		r := admissionRefusal(c.host.Host, refusal)
		return LanePlacement{}, &r, nil
	}
	r := laneReservation{host: c.host.Host, nodeID: node.ID, placedAt: now}
	p.reservations[laneKey{tenantID: tenantID, lane: lane}] = r
	return p.placement(lane, r), nil, nil
}

func (p *LanePlacer) placement(lane string, r laneReservation) LanePlacement {
	return LanePlacement{
		Lane:      lane,
		Host:      r.host,
		NodeID:    r.nodeID,
		PlacedAt:  r.placedAt,
		ExpiresAt: r.placedAt.Add(p.policy.ReservationTTL),
	}
}

// parkLocked records the lane with the samples it was refused on, so
// Readmit retries it only on a newer measurement (SF-PL-04).
func (p *LanePlacer) parkLocked(key laneKey, hosts []LaneHostMeasure, now time.Time, refusals []LanePlaceRefusal) LanePlacement {
	sampled := make(map[string]time.Time, len(hosts))
	for _, h := range hosts {
		sampled[h.Host] = h.SampledAt
	}
	parked := parkedLane{since: now, sampledAt: sampled}
	if prior, ok := p.parked[key]; ok {
		parked.since = prior.since
	}
	p.parked[key] = parked
	return LanePlacement{Lane: key.lane, Parked: true, Refusals: refusals}
}

// Parked returns the tenant's parked lanes, oldest first.
func (p *LanePlacer) Parked(tenantID string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.parkedOrderLocked(tenantID)
}

func (p *LanePlacer) parkedOrderLocked(tenantID string) []string {
	var lanes []string
	for key := range p.parked {
		if key.tenantID == tenantID {
			lanes = append(lanes, key.lane)
		}
	}
	sort.Slice(lanes, func(i, j int) bool {
		a := p.parked[laneKey{tenantID, lanes[i]}].since
		b := p.parked[laneKey{tenantID, lanes[j]}].since
		if !a.Equal(b) {
			return a.Before(b)
		}
		return lanes[i] < lanes[j]
	})
	return lanes
}

// Readmit retries the tenant's parked lanes, oldest first, each only when
// some host has a sample newer than the one it was parked on and no older
// than StaleAfter (SF-PL-04). It returns the lanes it placed; the rest
// stay parked.
func (p *LanePlacer) Readmit(ctx context.Context, tenantID string) ([]LanePlacement, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	hosts, err := p.measureLocked(ctx, tenantID, now)
	if err != nil {
		return nil, err
	}
	var placed []LanePlacement
	for _, lane := range p.parkedOrderLocked(tenantID) {
		key := laneKey{tenantID: tenantID, lane: lane}
		if !p.measurementMovedLocked(p.parked[key], hosts, now) {
			continue
		}
		placement, err := p.placeLocked(ctx, tenantID, lane, now)
		if err != nil {
			return placed, err
		}
		if !placement.Parked {
			placed = append(placed, placement)
		}
	}
	return placed, nil
}

func (p *LanePlacer) measurementMovedLocked(parked parkedLane, hosts []LaneHostMeasure, now time.Time) bool {
	for _, h := range hosts {
		if h.SampledAt.IsZero() || now.Sub(h.SampledAt) > p.policy.StaleAfter {
			continue
		}
		if prior, seen := parked.sampledAt[h.Host]; !seen || h.SampledAt.After(prior) {
			return true
		}
	}
	return false
}
