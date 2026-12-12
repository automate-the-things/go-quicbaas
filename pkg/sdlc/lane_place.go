package sdlc

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// Lane placement (SF-PL-01..05) is an adapter over the fleet's own
// placement layer: hosts come from orchestration.PlacementInventory, a
// host's room from orchestration.FleetAdmission, the fleet's slot bound from
// orchestration.FleetCapacityReader and a host's preparation from
// orchestration.HostAppraiser. The adapter adds only what the fleet does not
// hold: the disk floor and exclusions a project configures, one placement
// in flight per host, and the lanes parked until a host admits them.

// LaneHostRefusalReason names why a host did not take a lane.
type LaneHostRefusalReason string

const (
	// LaneHostExcluded: the host is in LanePlaceConfig.ExcludedHosts.
	LaneHostExcluded LaneHostRefusalReason = "excluded"
	// LaneHostMeasurementMissing: the fleet node report lacks a measurement
	// placement needs. This is an agent-fleet gap, not a host fault.
	LaneHostMeasurementMissing LaneHostRefusalReason = "measurement missing"
	// LaneHostDiskFull: the host's available disk is under the floor.
	LaneHostDiskFull LaneHostRefusalReason = "disk under floor"
	// LaneHostUnprepared: the host's appraisal did not verify it.
	LaneHostUnprepared LaneHostRefusalReason = "unprepared"
	// LaneHostPlacementInFlight: a placement on the host is not yet done.
	LaneHostPlacementInFlight LaneHostRefusalReason = "placement in flight"
	// LaneHostFleetFull: the fleet's declared or reported slots are used.
	LaneHostFleetFull LaneHostRefusalReason = "fleet at capacity"
	// LaneHostNoNodes: the host lists no node records.
	LaneHostNoNodes LaneHostRefusalReason = "no nodes"
)

// LaneHostRefusal is one host's refusal of a lane. Admission is set when
// the refusal is orchestration.FleetAdmission's own.
type LaneHostRefusal struct {
	Host      string                             `json:"host"`
	Reason    LaneHostRefusalReason              `json:"reason"`
	Admission orchestration.FleetAdmissionReason `json:"admission,omitempty"`
	Detail    string                             `json:"detail,omitempty"`
}

// String renders the refusal for a report line.
func (r LaneHostRefusal) String() string {
	reason := string(r.Reason)
	if r.Admission != "" {
		reason = string(r.Admission)
	}
	if r.Detail == "" {
		return r.Host + ": " + reason
	}
	return r.Host + ": " + reason + ": " + r.Detail
}

// LanePlaceRequest is the lane to place.
type LanePlaceRequest struct {
	LaneID string `json:"lane_id"`
}

// LanePlacement is the outcome of placing one lane: the chosen host and
// node, or Parked with every host's refusal.
type LanePlacement struct {
	TenantID string `json:"tenant_id"`
	LaneID   string `json:"lane_id"`
	Host     string `json:"host,omitempty"`
	NodeID   string `json:"node_id,omitempty"`
	// Room is the measured room on the chosen node when it was picked.
	Room     int               `json:"room,omitempty"`
	Parked   bool              `json:"parked"`
	Refusals []LaneHostRefusal `json:"refusals,omitempty"`
}

// LanePlaceConfig holds the thresholds a project configures. None of them
// has a value in code: a zero floor and an empty exclusion list apply no gate.
type LanePlaceConfig struct {
	// DiskFloorBytes is the least available disk a host must report.
	DiskFloorBytes int64 `json:"disk_floor_bytes"`
	// ExcludedHosts are hosts that take no lane, by PlacementHostIdentity.
	ExcludedHosts []string `json:"excluded_hosts,omitempty"`
}

// LaneNodeReader reads one fleet node record; orchestration.FleetRegistry
// satisfies it.
type LaneNodeReader interface {
	GetFleetNode(ctx context.Context, tenantID, nodeID string) (*orchestration.FleetNode, error)
}

// LaneHostEvidence returns the attestation evidence of a host for the
// appraiser. A nil evidence with no error means the host has none.
type LaneHostEvidence func(ctx context.Context, tenantID, host string) (*orchestration.HostEvidence, error)

// LanePlacerSources are the fleet layers the placer reads through.
type LanePlacerSources struct {
	Inventory orchestration.PlacementInventory
	Nodes     LaneNodeReader
	Capacity  orchestration.FleetCapacityReader
	Admission *orchestration.FleetAdmission
	// Load reports the jobs live per node host. Optional: none counts zero.
	Load orchestration.FleetLoadReporter
	// Appraiser and Evidence gate attested hosts. Optional, but both or
	// neither.
	Appraiser orchestration.HostAppraiser
	Evidence  LaneHostEvidence
	// Now is the clock. Optional: time.Now.
	Now func() time.Time
}

// ErrLanePlacerConfig is the class of a placer that cannot be built.
var ErrLanePlacerConfig = errors.New("sdlc: lane placer configuration invalid")

// ErrLanePlaceRequest is the class of a placement request that is invalid.
var ErrLanePlaceRequest = errors.New("sdlc: lane placement request invalid")

type parkedLane struct {
	tenantID string
	lane     LanePlaceRequest
}

// LanePlacer places lanes on measured hosts. It is safe for concurrent use:
// a placement is decided under one lock, and a host holding a placement in
// flight takes no other until Done releases it.
type LanePlacer struct {
	src      LanePlacerSources
	floor    int64
	excluded map[string]struct{}

	mu       sync.Mutex
	inFlight map[string]string // tenant/host identity -> lane ID
	parked   []parkedLane
}

// NewLanePlacer validates the sources and configuration.
func NewLanePlacer(src LanePlacerSources, cfg LanePlaceConfig) (*LanePlacer, error) {
	switch {
	case src.Inventory == nil:
		return nil, fmt.Errorf("%w: inventory is required", ErrLanePlacerConfig)
	case src.Nodes == nil:
		return nil, fmt.Errorf("%w: node reader is required", ErrLanePlacerConfig)
	case src.Capacity == nil:
		return nil, fmt.Errorf("%w: capacity reader is required", ErrLanePlacerConfig)
	case src.Admission == nil:
		return nil, fmt.Errorf("%w: admission is required", ErrLanePlacerConfig)
	case (src.Appraiser == nil) != (src.Evidence == nil):
		return nil, fmt.Errorf("%w: appraiser and evidence come together", ErrLanePlacerConfig)
	case cfg.DiskFloorBytes < 0:
		return nil, fmt.Errorf("%w: disk floor must not be negative", ErrLanePlacerConfig)
	}
	if src.Now == nil {
		src.Now = time.Now
	}
	excluded := make(map[string]struct{}, len(cfg.ExcludedHosts))
	for _, host := range cfg.ExcludedHosts {
		if id := orchestration.PlacementHostIdentity(host); id != "" {
			excluded[id] = struct{}{}
		}
	}
	return &LanePlacer{
		src:      src,
		floor:    cfg.DiskFloorBytes,
		excluded: excluded,
		inFlight: make(map[string]string),
	}, nil
}

// Place places one lane on the roomiest host that admits it. When none
// does, the lane is parked for Readmit and the result lists every host's
// refusal. An error means the fleet could not be read; nothing is parked.
func (p *LanePlacer) Place(ctx context.Context, tenantID string, lane LanePlaceRequest) (LanePlacement, error) {
	if tenantID == "" || lane.LaneID == "" {
		return LanePlacement{}, fmt.Errorf("%w: tenant and lane ID are required", ErrLanePlaceRequest)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	placement, err := p.placeLocked(ctx, tenantID, lane)
	if err != nil {
		return placement, err
	}
	p.unparkLocked(tenantID, lane.LaneID)
	if placement.Parked {
		p.parked = append(p.parked, parkedLane{tenantID: tenantID, lane: lane})
	}
	return placement, nil
}

// Readmit tries every lane the tenant has parked, oldest first, and returns
// the placements made. A lane no host admits stays parked in its place.
func (p *LanePlacer) Readmit(ctx context.Context, tenantID string) ([]LanePlacement, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var placed []LanePlacement
	kept := p.parked[:0:0]
	for i, entry := range p.parked {
		if entry.tenantID != tenantID {
			kept = append(kept, entry)
			continue
		}
		placement, err := p.placeLocked(ctx, tenantID, entry.lane)
		if err != nil {
			p.parked = append(kept, p.parked[i:]...)
			return placed, err
		}
		if placement.Parked {
			kept = append(kept, entry)
			continue
		}
		placed = append(placed, placement)
	}
	p.parked = kept
	return placed, nil
}

// Parked returns the tenant's parked lane IDs, oldest first.
func (p *LanePlacer) Parked(tenantID string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ids []string
	for _, entry := range p.parked {
		if entry.tenantID == tenantID {
			ids = append(ids, entry.lane.LaneID)
		}
	}
	return ids
}

// Done releases the host a placement holds, once its lane is launched (or
// abandoned), so the host takes its next placement.
func (p *LanePlacer) Done(placement LanePlacement) {
	if placement.Parked || placement.Host == "" {
		return
	}
	key := inFlightKey(placement.TenantID, placement.Host)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inFlight[key] == placement.LaneID {
		delete(p.inFlight, key)
	}
}

func inFlightKey(tenantID, host string) string {
	return tenantID + "/" + orchestration.PlacementHostIdentity(host)
}

func (p *LanePlacer) unparkLocked(tenantID, laneID string) {
	for i, entry := range p.parked {
		if entry.tenantID == tenantID && entry.lane.LaneID == laneID {
			p.parked = append(p.parked[:i:i], p.parked[i+1:]...)
			return
		}
	}
}

type laneCandidate struct {
	host   string
	nodeID string
	room   int
}

func (p *LanePlacer) placeLocked(ctx context.Context, tenantID string, lane LanePlaceRequest) (LanePlacement, error) {
	now := p.src.Now()
	result := LanePlacement{TenantID: tenantID, LaneID: lane.LaneID}

	hosts, err := p.src.Inventory.PlacementHosts(ctx, tenantID)
	if err != nil {
		return result, fmt.Errorf("sdlc: lane placement: inventory: %w", err)
	}
	capacity, err := p.src.Capacity.FleetCapacity(ctx, now)
	if err != nil {
		return result, fmt.Errorf("sdlc: lane placement: fleet capacity: %w", err)
	}
	var live map[string]int
	if p.src.Load != nil {
		live = p.src.Load.LiveJobsByHost()
	}
	if capacity.Known() {
		used := 0
		for _, n := range live {
			used += n
		}
		if used >= capacity.Slots {
			detail := strconv.Itoa(used) + " of " + strconv.Itoa(capacity.Slots) + " fleet slots in use"
			for _, host := range hosts {
				result.Refusals = append(result.Refusals, LaneHostRefusal{Host: host.Host, Reason: LaneHostFleetFull, Detail: detail})
			}
			result.Parked = true
			return result, nil
		}
	}

	var best *laneCandidate
	for _, host := range hosts {
		candidate, refusal, err := p.measureHost(ctx, tenantID, host, live, now)
		if err != nil {
			return result, err
		}
		if refusal != nil {
			result.Refusals = append(result.Refusals, *refusal)
			continue
		}
		if best == nil || candidate.room > best.room {
			best = candidate
		}
	}
	if best == nil {
		result.Parked = true
		sort.SliceStable(result.Refusals, func(i, j int) bool { return result.Refusals[i].Host < result.Refusals[j].Host })
		return result, nil
	}
	p.inFlight[inFlightKey(tenantID, best.host)] = lane.LaneID
	result.Host, result.NodeID, result.Room = best.host, best.nodeID, best.room
	result.Refusals = nil
	return result, nil
}

// measureHost returns the host's roomiest admitting node, or the host's
// refusal. The gates run cheapest first; the appraisal runs last.
func (p *LanePlacer) measureHost(ctx context.Context, tenantID string, host orchestration.PlacementHost, live map[string]int, now time.Time) (*laneCandidate, *LaneHostRefusal, error) {
	id := orchestration.PlacementHostIdentity(host.Host)
	refuse := func(reason LaneHostRefusalReason, detail string) (*laneCandidate, *LaneHostRefusal, error) {
		return nil, &LaneHostRefusal{Host: id, Reason: reason, Detail: detail}, nil
	}
	if _, ok := p.excluded[id]; ok {
		return refuse(LaneHostExcluded, "")
	}
	if laneID, busy := p.inFlight[inFlightKey(tenantID, id)]; busy {
		return refuse(LaneHostPlacementInFlight, "lane "+laneID)
	}
	if len(host.NodeIDs) == 0 {
		return refuse(LaneHostNoNodes, "")
	}

	var (
		best      *laneCandidate
		lastRefus *LaneHostRefusal
	)
	for _, nodeID := range host.NodeIDs {
		node, err := p.src.Nodes.GetFleetNode(ctx, tenantID, nodeID)
		if err != nil {
			return nil, nil, fmt.Errorf("sdlc: lane placement: node %s: %w", nodeID, err)
		}
		if node == nil || node.HostMetrics == nil {
			lastRefus = &LaneHostRefusal{Host: id, Reason: LaneHostMeasurementMissing, Detail: "node " + nodeID + " reports no host metrics (agent-fleet gap)"}
			continue
		}
		disk, read := node.HostMetrics.DiskAvailableBytes.Value()
		if !read {
			lastRefus = &LaneHostRefusal{Host: id, Reason: LaneHostMeasurementMissing, Detail: "node " + nodeID + " reports no disk_available_bytes (agent-fleet gap)"}
			continue
		}
		if disk < float64(p.floor) {
			lastRefus = &LaneHostRefusal{
				Host:   id,
				Reason: LaneHostDiskFull,
				Detail: strconv.FormatFloat(disk, 'f', 0, 64) + " bytes available, floor " + strconv.FormatInt(p.floor, 10),
			}
			continue
		}
		load := orchestration.FleetNodeLoad{Live: live[node.Host]}
		if refusal := p.src.Admission.Admit(node, load, now); refusal != nil {
			lastRefus = &LaneHostRefusal{Host: id, Reason: LaneHostRefusalReason(refusal.Reason), Admission: refusal.Reason, Detail: refusal.Detail}
			continue
		}
		room := p.src.Admission.MeasuredRoom(node.HostMetrics)
		if best == nil || room > best.room {
			best = &laneCandidate{host: id, nodeID: nodeID, room: room}
		}
	}
	if best == nil {
		return nil, lastRefus, nil
	}
	if refusal, err := p.appraise(ctx, tenantID, id); err != nil || refusal != nil {
		return nil, refusal, err
	}
	return best, nil, nil
}

// appraise refuses a host whose attestation does not verify. An appraisal
// that cannot run refuses the host too: an unproven host is not prepared.
func (p *LanePlacer) appraise(ctx context.Context, tenantID, host string) (*LaneHostRefusal, error) {
	if p.src.Appraiser == nil {
		return nil, nil
	}
	evidence, err := p.src.Evidence(ctx, tenantID, host)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return &LaneHostRefusal{Host: host, Reason: LaneHostUnprepared, Detail: "evidence: " + err.Error()}, nil
	}
	if evidence == nil {
		return &LaneHostRefusal{Host: host, Reason: LaneHostUnprepared, Detail: "no attestation evidence"}, nil
	}
	appraisal, err := p.src.Appraiser.AppraiseHost(ctx, evidence)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return &LaneHostRefusal{Host: host, Reason: LaneHostUnprepared, Detail: "appraisal: " + err.Error()}, nil
	}
	if appraisal == nil || !appraisal.Verified {
		detail := "appraisal did not verify"
		if appraisal != nil && len(appraisal.Failures) > 0 {
			detail += ": " + appraisal.Failures[0].Check
		}
		return &LaneHostRefusal{Host: host, Reason: LaneHostUnprepared, Detail: detail}, nil
	}
	return nil, nil
}
