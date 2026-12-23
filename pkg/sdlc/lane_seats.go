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
	"time"
)

// LanePolicy is a project's lane configuration (SF-LN-01, SF-LN-03): how
// many lanes it keeps in flight and who works which issue. Both are
// configuration with no built-in default (plan 2360 line 34: caps and
// thresholds are configuration, never constants in code).
type LanePolicy struct {
	// Seats is how many lanes run at once. Required and positive.
	Seats int `json:"seats"`

	// Routing chooses each lane's Agent.
	Routing LaneRouting `json:"routing,omitzero"`
}

// Validate refuses a policy without a positive seat count or with an
// incomplete or malformed routing table.
func (p LanePolicy) Validate() error {
	if p.Seats <= 0 {
		return &InvalidInputError{
			Field:   "lanes.seats",
			Message: "is required and must be positive: a project's seat count has no default",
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
// in the order given (the caller ranks them), at most policy.Seats less the
// running lanes, skipping an issue a lane already works and an issue listed
// twice. None when every seat is taken, and none when the policy has no
// positive seat count: there is no default, so it fails closed.
func RefillSeats(policy LanePolicy, running []LaneSeat, ready []OpenIssue) []OpenIssue {
	free := policy.Seats - len(running)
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
