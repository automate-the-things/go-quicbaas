package sdlc

import (
	"strconv"
	"time"
)

// DefaultLaneSeats is how many lanes a project keeps in flight when its lane
// policy names no seat count: "keep at least three issues in flight".
const DefaultLaneSeats = 3

// LanePolicy is a project's lane configuration: how many lanes it keeps in
// flight and who works which issue.
type LanePolicy struct {
	// Seats is how many lanes run at once. Zero takes DefaultLaneSeats.
	Seats int `json:"seats,omitempty"`

	// Routing chooses each lane's Agent.
	Routing LaneRouting `json:"routing,omitzero"`
}

// EffectiveSeats returns the configured seat count, or the default when none
// is set.
func (p LanePolicy) EffectiveSeats() int {
	if p.Seats == 0 {
		return DefaultLaneSeats
	}
	return p.Seats
}

// Validate refuses a negative seat count or a malformed routing table.
func (p LanePolicy) Validate() error {
	if p.Seats < 0 {
		return &InvalidInputError{
			Field:   "lanes.seats",
			Message: "use zero for the default (" + strconv.Itoa(DefaultLaneSeats) + "), not a negative",
		}
	}
	return p.Routing.Validate()
}

// LaneSeat is one seat taken by a running lane.
type LaneSeat struct {
	Issue   int       `json:"issue"`
	Lane    string    `json:"lane"`
	Started time.Time `json:"started"`
}

// RefillSeats returns the ready issues that fill the free seats (SF-LN-03):
// in the order given (the caller ranks them), at most EffectiveSeats() less
// the running lanes, skipping an issue a lane already works and an issue
// listed twice. None when every seat is taken.
func RefillSeats(policy LanePolicy, running []LaneSeat, ready []OpenIssue) []OpenIssue {
	free := policy.EffectiveSeats() - len(running)
	if free <= 0 {
		return nil
	}
	taken := make(map[int]bool, len(running)+free)
	for _, seat := range running {
		taken[seat.Issue] = true
	}
	start := make([]OpenIssue, 0, free)
	for _, issue := range ready {
		if len(start) == free {
			break
		}
		if taken[issue.Number] {
			continue
		}
		taken[issue.Number] = true
		start = append(start, issue)
	}
	return start
}
