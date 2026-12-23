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

import "strconv"

// LaneRecoveryAction is what a pass should do about one lane (SF-LN-05,
// SF-LN-06). The decision is pure; the pass that acts on it (through the
// session resumer) is a later slice.
type LaneRecoveryAction string

const (
	// LaneRecoveryNone leaves the lane as it is.
	LaneRecoveryNone LaneRecoveryAction = "none"
	// LaneRecoveryWait leaves a stalled lane until it has been stuck for KillResumeAfter.
	LaneRecoveryWait LaneRecoveryAction = "wait"
	// LaneRecoveryKillAndResume ends a stuck lane and resumes it (SF-LN-05).
	LaneRecoveryKillAndResume LaneRecoveryAction = "kill_and_resume"
	// LaneRecoveryResumeFromBranch relaunches an ended lane from its fetched
	// branch with the resume line (SF-LN-06).
	LaneRecoveryResumeFromBranch LaneRecoveryAction = "resume_from_branch"
	// LaneRecoveryEscalate hands the lane to the agent step (SF-LN-07): the
	// restart rules are used up, or there is no branch to resume from.
	LaneRecoveryEscalate LaneRecoveryAction = "escalate"
)

// LaneRecoveryConfig bounds the automatic recoveries of one lane.
type LaneRecoveryConfig struct {
	// MaxRecoveries is the recoveries allowed before escalation (SF-LN-05,
	// SF-LN-06). It has no default in code: per docs/plans/2360.md line 34
	// it is configuration in qrdb, and Validate refuses zero or a negative.
	MaxRecoveries int
}

// Validate refuses a zero or negative bound: the limit is required.
func (c LaneRecoveryConfig) Validate() error {
	if c.MaxRecoveries <= 0 {
		return &InvalidInputError{
			Field:   "lanes.max_recoveries",
			Message: "is required and must be positive: the recovery limit has no default",
		}
	}
	return nil
}

// LaneRecovery is the decision for one lane.
type LaneRecovery struct {
	Action LaneRecoveryAction
	// ResumeFrom is the commit a resume starts from: the lane's fetched branch tip.
	ResumeFrom string
	Reason     string
}

// PlanLaneRecovery decides what to do about one classified lane, given how
// many recoveries it has already had. A lane stalled for KillResumeAfter is
// killed and resumed, one stalled for less is waited on; a crash or the
// session cap resumes from the fetched branch tip. A lane with no branch tip
// is escalated, never started afresh, and so is one whose recoveries are used
// up. Running, idle and limited lanes need nothing here (account rotation is
// a separate step). Both configurations must have passed Validate; they are
// used as given, with no defaults (SF-LN-05, SF-LN-06, SF-LN-08, plan 2360
// line 34).
func PlanLaneRecovery(st LaneStatus, obs LaneObservation, recoveries int, cfg LaneStatusConfig, rc LaneRecoveryConfig) LaneRecovery {
	var action LaneRecoveryAction
	var reason string
	switch {
	case st.State == LaneStalled && st.StalledFor >= cfg.KillResumeAfter:
		action, reason = LaneRecoveryKillAndResume, "stuck for "+st.StalledFor.String()+", at least "+cfg.KillResumeAfter.String()
	case st.State == LaneStalled:
		return LaneRecovery{Action: LaneRecoveryWait, Reason: "stuck for " + st.StalledFor.String() + ", under " + cfg.KillResumeAfter.String()}
	case st.State == LaneDone && (st.EndReason == LaneEndCrash || st.EndReason == LaneEndSessionCap):
		action, reason = LaneRecoveryResumeFromBranch, "ended by "+string(st.EndReason)
	default:
		return LaneRecovery{Action: LaneRecoveryNone, Reason: "lane is " + string(st.State) + ", nothing to recover"}
	}
	if limit := rc.MaxRecoveries; recoveries >= limit {
		return LaneRecovery{Action: LaneRecoveryEscalate, Reason: reason + "; " + strconv.Itoa(recoveries) + " recoveries of " + strconv.Itoa(limit) + " used, an agent decides"}
	}
	if obs.BranchTip == "" {
		return LaneRecovery{Action: LaneRecoveryEscalate, Reason: reason + "; no fetched branch tip to resume from, and a fresh start is never taken"}
	}
	return LaneRecovery{Action: action, ResumeFrom: obs.BranchTip, Reason: reason}
}
