package sdlc

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// Lane placement (SF-PL-01..05) is an adapter over the fleet's own
// placement layer: hosts come from orchestration.PlacementInventory, a
// host's room from orchestration.FleetAdmission, the fleet's slot bound from
// orchestration.FleetCapacityReader and a host's preparation from
// container.HostAppraiser. The adapter adds only what the fleet does not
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
// the refusal is orchestration.FleetAdmission's own. Detail is fixed text
// fit for a report; Cause is the error of a source that failed, for the
// operator's log, and is never serialised: a source's error text may name
// internal endpoints.
type LaneHostRefusal struct {
	Host      string                             `json:"host"`
	Reason    LaneHostRefusalReason              `json:"reason"`
	Admission orchestration.FleetAdmissionReason `json:"admission,omitempty"`
	Detail    string                             `json:"detail,omitempty"`
	Cause     error                              `json:"-"`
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
// has a value in code: a zero floor and an empty exclusion list apply no
// gate, and the hold TTL must be set.
type LanePlaceConfig struct {
	// DiskFloorBytes is the least available disk a host must report.
	DiskFloorBytes int64 `json:"disk_floor_bytes"`
	// ExcludedHosts are hosts that take no lane, by PlacementHostIdentity.
	ExcludedHosts []string `json:"excluded_hosts,omitempty"`
	// HoldTTL is how long a placement holds its host when Done is never
	// called for it. It is required: a hold a lost caller never releases
	// would otherwise refuse the host until the process restarts.
	HoldTTL time.Duration `json:"hold_ttl"`
}

// LaneNodeReader reads one fleet node record; fleetregistry.FleetRegistry
// satisfies it.
type LaneNodeReader interface {
	GetFleetNode(ctx context.Context, tenantID, nodeID string) (*fleetregistry.FleetNode, error)
}

// LaneHostEvidence returns the attestation evidence of a host for the
// appraiser. A nil evidence with no error means the host has none.
type LaneHostEvidence func(ctx context.Context, tenantID, host string) (*container.HostEvidence, error)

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
	Appraiser container.HostAppraiser
	Evidence  LaneHostEvidence
	// Now is the clock. Optional: time.Now.
	Now func() time.Time
}

// ErrLanePlacerConfig is the class of a placer that cannot be built.
var ErrLanePlacerConfig = errors.New("sdlc: lane placer configuration invalid")

// ErrLanePlaceRequest is the class of a placement request that is invalid.
var ErrLanePlaceRequest = errors.New("sdlc: lane placement request invalid")

// ErrLaneAlreadyPlaced is a placement of a lane that already holds a host,
// or that another call is placing now. Placing it again would put one lane
// on two hosts.
var ErrLaneAlreadyPlaced = fmt.Errorf("%w: lane already placed or being placed", ErrLanePlaceRequest)

type parkedLane struct {
	tenantID string
	lane     LanePlaceRequest
}

// laneHold is a host held by a placement until Done or its expiry.
type laneHold struct {
	tenantID string
	laneID   string
	until    time.Time
}

// LanePlacer places lanes on measured hosts. It is safe for concurrent use.
// The fleet reads, the evidence source and the appraiser run outside the
// placer's lock; the lock is held only to read and claim the holds, so a slow
// source delays only the placement that waits on it. A host holding a
// placement takes no other until Done releases it or the hold's TTL lapses,
// and every hold counts against the fleet's slots until then.
type LanePlacer struct {
	src      LanePlacerSources
	floor    int64
	excluded map[string]struct{}
	ttl      time.Duration

	mu       sync.Mutex
	inFlight map[string]laneHold // tenant/host identity -> hold
	placing  map[string]struct{} // tenant/lane ID being placed now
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
	case cfg.HoldTTL <= 0:
		return nil, fmt.Errorf("%w: hold TTL must be positive", ErrLanePlacerConfig)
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
		ttl:      cfg.HoldTTL,
		inFlight: make(map[string]laneHold),
		placing:  make(map[string]struct{}),
	}, nil
}

// Place places one lane on the roomiest host that admits it. When none
// does, the lane is parked for Readmit and the result lists every host's
// refusal. An error means the fleet could not be read, or the lane is
// already placed (ErrLaneAlreadyPlaced); nothing is parked. The caller calls
// Done on a placement once its lane is launched or abandoned.
func (p *LanePlacer) Place(ctx context.Context, tenantID string, lane LanePlaceRequest) (LanePlacement, error) {
	if tenantID == "" || lane.LaneID == "" {
		return LanePlacement{}, fmt.Errorf("%w: tenant and lane ID are required", ErrLanePlaceRequest)
	}
	placement, err := p.place(ctx, tenantID, lane)
	if err != nil {
		return placement, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unparkLocked(tenantID, lane.LaneID)
	if placement.Parked {
		p.parked = append(p.parked, parkedLane{tenantID: tenantID, lane: lane})
	}
	return placement, nil
}

// Readmit tries every lane the tenant has parked, oldest first, and returns
// the placements made. A lane no host admits stays parked in its place, and
// so does a lane another call is placing now. On an error Readmit stops and
// returns the placements made before it with the error: each of them holds
// its host, and the caller calls Done on each, as on any placement.
func (p *LanePlacer) Readmit(ctx context.Context, tenantID string) ([]LanePlacement, error) {
	p.mu.Lock()
	var lanes []LanePlaceRequest
	for _, entry := range p.parked {
		if entry.tenantID == tenantID {
			lanes = append(lanes, entry.lane)
		}
	}
	p.mu.Unlock()

	var placed []LanePlacement
	for _, lane := range lanes {
		placement, err := p.place(ctx, tenantID, lane)
		if errors.Is(err, ErrLaneAlreadyPlaced) {
			continue
		}
		if err != nil {
			return placed, fmt.Errorf("sdlc: lane readmit %s: %w", lane.LaneID, err)
		}
		if placement.Parked {
			continue
		}
		p.mu.Lock()
		p.unparkLocked(tenantID, lane.LaneID)
		p.mu.Unlock()
		placed = append(placed, placement)
	}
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
// abandoned), so the host takes its next placement. A hold Done is never
// called for lapses after LanePlaceConfig.HoldTTL.
func (p *LanePlacer) Done(placement LanePlacement) {
	if placement.Parked || placement.Host == "" {
		return
	}
	key := inFlightKey(placement.TenantID, placement.Host)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inFlight[key].laneID == placement.LaneID {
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

// holdsLocked drops the holds that have lapsed by now and returns a copy of
// the rest, every tenant's.
func (p *LanePlacer) holdsLocked(now time.Time) map[string]laneHold {
	holds := make(map[string]laneHold, len(p.inFlight))
	for key, hold := range p.inFlight {
		if !now.Before(hold.until) {
			delete(p.inFlight, key)
			continue
		}
		holds[key] = hold
	}
	return holds
}

// beginLocked marks the lane as being placed, unless it is already being
// placed or holds a host.
func (p *LanePlacer) beginLocked(tenantID, laneID string, now time.Time) bool {
	laneKey := tenantID + "/" + laneID
	if _, busy := p.placing[laneKey]; busy {
		return false
	}
	for _, hold := range p.holdsLocked(now) {
		if hold.tenantID == tenantID && hold.laneID == laneID {
			return false
		}
	}
	p.placing[laneKey] = struct{}{}
	return true
}

type laneCandidate struct {
	host   string
	nodeID string
	room   int
}

// place decides one lane's placement. It reads the fleet and appraises the
// candidates without the lock, then claims the chosen host under it,
// checking again that the host is free and the fleet has a slot.
func (p *LanePlacer) place(ctx context.Context, tenantID string, lane LanePlaceRequest) (LanePlacement, error) {
	now := p.src.Now()
	result := LanePlacement{TenantID: tenantID, LaneID: lane.LaneID}

	p.mu.Lock()
	begun := p.beginLocked(tenantID, lane.LaneID, now)
	held := p.holdsLocked(now)
	p.mu.Unlock()
	if !begun {
		return result, fmt.Errorf("%w: lane %s", ErrLaneAlreadyPlaced, lane.LaneID)
	}
	defer func() {
		p.mu.Lock()
		delete(p.placing, tenantID+"/"+lane.LaneID)
		p.mu.Unlock()
	}()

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
	liveTotal := 0
	for _, n := range live {
		liveTotal += n
	}
	// fleetFull reports the slots used, live jobs and holds alike, when they
	// fill the fleet's known capacity.
	fleetFull := func(holds int) (string, bool) {
		used := liveTotal + holds
		if !capacity.Known() || used < capacity.Slots {
			return "", false
		}
		return strconv.Itoa(used) + " of " + strconv.Itoa(capacity.Slots) + " fleet slots in use, placements in flight included", true
	}
	refuseFull := func(detail string, hostNames []string) LanePlacement {
		for _, host := range hostNames {
			result.Refusals = append(result.Refusals, LaneHostRefusal{Host: orchestration.PlacementHostIdentity(host), Reason: LaneHostFleetFull, Detail: detail})
		}
		result.Parked = true
		sortRefusals(result.Refusals)
		return result
	}
	if detail, full := fleetFull(len(held)); full {
		names := make([]string, 0, len(hosts))
		for _, host := range hosts {
			names = append(names, host.Host)
		}
		return refuseFull(detail, names), nil
	}

	var candidates []laneCandidate
	for _, host := range hosts {
		candidate, refusal, err := p.measureHost(ctx, tenantID, host, live, held, now)
		if err != nil {
			return result, err
		}
		if refusal != nil {
			result.Refusals = append(result.Refusals, *refusal)
			continue
		}
		candidates = append(candidates, *candidate)
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].room > candidates[j].room })

	for i, candidate := range candidates {
		refusal, err := p.appraise(ctx, tenantID, candidate.host)
		if err != nil {
			return result, err
		}
		if refusal != nil {
			result.Refusals = append(result.Refusals, *refusal)
			continue
		}
		claimed, busyLane, fullDetail := p.claim(tenantID, lane.LaneID, candidate.host, fleetFull)
		if fullDetail != "" {
			names := make([]string, 0, len(candidates)-i)
			for _, rest := range candidates[i:] {
				names = append(names, rest.host)
			}
			return refuseFull(fullDetail, names), nil
		}
		if !claimed {
			result.Refusals = append(result.Refusals, LaneHostRefusal{Host: candidate.host, Reason: LaneHostPlacementInFlight, Detail: "lane " + busyLane})
			continue
		}
		result.Host, result.NodeID, result.Room = candidate.host, candidate.nodeID, candidate.room
		result.Refusals = nil
		return result, nil
	}
	result.Parked = true
	sortRefusals(result.Refusals)
	return result, nil
}

// claim takes the host's hold for the lane when the host holds none and the
// fleet has a slot. It returns the lane holding the host when it is busy, or
// the fleet-full detail when the slots are used.
func (p *LanePlacer) claim(tenantID, laneID, host string, fleetFull func(int) (string, bool)) (bool, string, string) {
	now := p.src.Now()
	key := inFlightKey(tenantID, host)
	p.mu.Lock()
	defer p.mu.Unlock()
	holds := p.holdsLocked(now)
	if hold, busy := holds[key]; busy {
		return false, hold.laneID, ""
	}
	if detail, full := fleetFull(len(holds)); full {
		return false, "", detail
	}
	p.inFlight[key] = laneHold{tenantID: tenantID, laneID: laneID, until: now.Add(p.ttl)}
	return true, "", ""
}

func sortRefusals(refusals []LaneHostRefusal) {
	sort.SliceStable(refusals, func(i, j int) bool { return refusals[i].Host < refusals[j].Host })
}

// measureHost returns the host's roomiest admitting node, or the host's
// refusal. held is the holds read when the placement began; claim checks the
// chosen host again under the lock. The appraisal runs after, on candidates.
func (p *LanePlacer) measureHost(ctx context.Context, tenantID string, host orchestration.PlacementHost, live map[string]int, held map[string]laneHold, now time.Time) (*laneCandidate, *LaneHostRefusal, error) {
	id := orchestration.PlacementHostIdentity(host.Host)
	refuse := func(reason LaneHostRefusalReason, detail string) (*laneCandidate, *LaneHostRefusal, error) {
		return nil, &LaneHostRefusal{Host: id, Reason: reason, Detail: detail}, nil
	}
	if _, ok := p.excluded[id]; ok {
		return refuse(LaneHostExcluded, "")
	}
	if hold, busy := held[inFlightKey(tenantID, id)]; busy {
		return refuse(LaneHostPlacementInFlight, "lane "+hold.laneID)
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
	return best, nil, nil
}

// appraise refuses a host whose attestation does not verify. An appraisal
// that cannot run refuses the host too: an unproven host is not prepared.
// A source's error is kept in the refusal's Cause, out of its Detail.
func (p *LanePlacer) appraise(ctx context.Context, tenantID, host string) (*LaneHostRefusal, error) {
	if p.src.Appraiser == nil {
		return nil, nil
	}
	evidence, err := p.src.Evidence(ctx, tenantID, host)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return &LaneHostRefusal{Host: host, Reason: LaneHostUnprepared, Detail: "attestation evidence could not be read", Cause: fmt.Errorf("sdlc: lane placement: evidence of %s: %w", host, err)}, nil
	}
	if evidence == nil {
		return &LaneHostRefusal{Host: host, Reason: LaneHostUnprepared, Detail: "no attestation evidence"}, nil
	}
	appraisal, err := p.src.Appraiser.AppraiseHost(ctx, evidence)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return &LaneHostRefusal{Host: host, Reason: LaneHostUnprepared, Detail: "appraisal could not run", Cause: fmt.Errorf("sdlc: lane placement: appraisal of %s: %w", host, err)}, nil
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
