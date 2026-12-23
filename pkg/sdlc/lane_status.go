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

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// LaneState is what a lane is doing, as a pass sees it (SF-LN-04).
type LaneState string

const (
	// LaneRunning is a lane that is working, or quiet for less than its bounds.
	LaneRunning LaneState = "running"
	// LaneDone is a lane that has ended: idle grace, the session cap or a crash.
	LaneDone LaneState = "done"
	// LaneLimited is a lane its account's usage limit stopped.
	LaneLimited LaneState = "limited"
	// LaneStalled is a lane with no log event for StallAfter and no
	// background task, or one the job stall detector found stalled.
	LaneStalled LaneState = "stalled"
)

// LaneEndReason records why a lane ended (SF-LN-04).
type LaneEndReason string

const (
	// LaneEndNone is a lane that has not ended.
	LaneEndNone LaneEndReason = "none"
	// LaneEndIdle is a lane that gave its result and stayed quiet for the idle grace.
	LaneEndIdle LaneEndReason = "idle"
	// LaneEndSessionCap is a lane that reached the session cap.
	LaneEndSessionCap LaneEndReason = "session_cap"
	// LaneEndLimit is a lane its account's usage limit stopped.
	LaneEndLimit LaneEndReason = "limit"
	// LaneEndCrash is a lane whose process exited with no result.
	LaneEndCrash LaneEndReason = "crash"
)

// LaneStatusConfig holds the bounds a lane is classified against (SF-LN-04,
// SF-LN-05). They have no default in code: per docs/plans/2360.md line 34 caps
// and thresholds are configuration in qrdb, and Validate refuses a missing
// (zero) or negative bound.
type LaneStatusConfig struct {
	StallAfter      time.Duration
	IdleGrace       time.Duration
	SessionCap      time.Duration
	KillResumeAfter time.Duration
}

// Validate refuses a zero or negative bound: every bound is required.
func (c LaneStatusConfig) Validate() error {
	for _, f := range []struct {
		field string
		value time.Duration
	}{
		{"lanes.stall_after", c.StallAfter},
		{"lanes.idle_grace", c.IdleGrace},
		{"lanes.session_cap", c.SessionCap},
		{"lanes.kill_resume_after", c.KillResumeAfter},
	} {
		if f.value <= 0 {
			return &InvalidInputError{Field: f.field, Message: "is required and must be positive: lane bounds have no default"}
		}
	}
	return nil
}

// LaneObservation is what a pass has read about one lane. The decisions in
// this file read only it, their configuration and the time they are given.
type LaneObservation struct {
	Lane  string
	Issue int

	// Started is when the lane's session began; LastEvent is its last log event.
	Started   time.Time
	LastEvent time.Time

	// BackgroundTaskLive is a background task still running in the session:
	// a quiet lane waiting on one is not stalled.
	BackgroundTaskLive bool
	// ResultSeen is the session's final result in the log.
	ResultSeen bool
	// Exited is the lane's process gone.
	Exited bool
	// LimitHit is the account's usage limit reported by the session.
	LimitHit bool

	// BranchTip is the lane's last fetched commit, the point a resume starts from.
	BranchTip string

	// JobVerdict is the job stall detector's verdict on the lane's job, if
	// any. This package does not detect stalls a second way from it: a
	// stalled verdict is taken as is, and session_unknown concludes nothing.
	JobVerdict orchestration.JobStallVerdict
}

// LaneStatus is one lane's classification.
type LaneStatus struct {
	State     LaneState
	EndReason LaneEndReason
	// StalledFor is how long the lane has had no log event, when stalled.
	StalledFor time.Duration
	Detail     string
}

// ClassifyLane classifies one lane at now (SF-LN-04). The precedence is
// limit, crash (exited with no result), session cap, idle (result seen, no
// background task, quiet for the idle grace), stalled, running. A job verdict
// of session_unknown never makes a lane stalled: nothing was concluded.
// cfg must have passed Validate and is used as given: there are no defaults
// (SF-LN-04, SF-LN-05, plan 2360 line 34).
func ClassifyLane(obs LaneObservation, cfg LaneStatusConfig, now time.Time) LaneStatus {
	quiet := now.Sub(obs.LastEvent)
	if obs.LastEvent.IsZero() {
		quiet = now.Sub(obs.Started)
	}
	switch {
	case obs.LimitHit:
		return LaneStatus{State: LaneLimited, EndReason: LaneEndLimit, Detail: "the account's usage limit stopped the lane"}
	case obs.Exited && !obs.ResultSeen:
		return LaneStatus{State: LaneDone, EndReason: LaneEndCrash, Detail: "the lane exited with no result"}
	case !obs.Started.IsZero() && now.Sub(obs.Started) >= cfg.SessionCap:
		return LaneStatus{State: LaneDone, EndReason: LaneEndSessionCap, Detail: "the lane reached the " + cfg.SessionCap.String() + " session cap"}
	case obs.ResultSeen && (obs.Exited || (!obs.BackgroundTaskLive && quiet >= cfg.IdleGrace)):
		return LaneStatus{State: LaneDone, EndReason: LaneEndIdle, Detail: "the lane gave its result and stayed quiet for the idle grace"}
	case obs.JobVerdict == orchestration.JobStallStalled:
		return LaneStatus{State: LaneStalled, EndReason: LaneEndNone, StalledFor: quiet, Detail: "the job stall detector found the lane's job stalled"}
	case !obs.BackgroundTaskLive && quiet >= cfg.StallAfter:
		return LaneStatus{State: LaneStalled, EndReason: LaneEndNone, StalledFor: quiet, Detail: "no log event for " + quiet.String() + " and no background task"}
	}
	return LaneStatus{State: LaneRunning, EndReason: LaneEndNone}
}
