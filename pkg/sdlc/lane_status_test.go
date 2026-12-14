package sdlc

import (
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

var laneNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

// quietFor is a lane started an hour ago whose last log event was d ago.
func quietFor(d time.Duration) LaneObservation {
	return LaneObservation{Lane: "fn1", Issue: 2360, Started: laneNow.Add(-time.Hour), LastEvent: laneNow.Add(-d), BranchTip: "abc123"}
}

func TestSF_LN_04_ClassifyLaneStateAndEndReason(t *testing.T) {
	with := func(obs LaneObservation, f func(*LaneObservation)) LaneObservation { f(&obs); return obs }
	lc := laneTestConfig()
	stall5 := laneTestConfig()
	stall5.StallAfter = 5 * time.Minute

	for name, tc := range map[string]struct {
		obs    LaneObservation
		cfg    LaneStatusConfig
		state  LaneState
		reason LaneEndReason
	}{
		"fresh event running":         {obs: quietFor(time.Second), cfg: lc, state: LaneRunning, reason: LaneEndNone},
		"quiet 14m59s running":        {obs: quietFor(15*time.Minute - time.Second), cfg: lc, state: LaneRunning, reason: LaneEndNone},
		"quiet 15m stalled":           {obs: quietFor(15 * time.Minute), cfg: lc, state: LaneStalled, reason: LaneEndNone},
		"quiet 15m with live task":    {obs: with(quietFor(15*time.Minute), func(o *LaneObservation) { o.BackgroundTaskLive = true }), cfg: lc, state: LaneRunning, reason: LaneEndNone},
		"configured stall bound":      {obs: quietFor(5 * time.Minute), cfg: stall5, state: LaneStalled, reason: LaneEndNone},
		"job verdict stalled":         {obs: with(quietFor(time.Minute), func(o *LaneObservation) { o.JobVerdict = orchestration.JobStallStalled }), cfg: lc, state: LaneStalled, reason: LaneEndNone},
		"job verdict session_unknown": {obs: with(quietFor(time.Minute), func(o *LaneObservation) { o.JobVerdict = orchestration.JobStallSessionUnknown }), cfg: lc, state: LaneRunning, reason: LaneEndNone},
		"job verdict idle":            {obs: with(quietFor(time.Minute), func(o *LaneObservation) { o.JobVerdict = orchestration.JobStallIdle }), cfg: lc, state: LaneRunning, reason: LaneEndNone},
		"result quiet 19s running":    {obs: with(quietFor(19*time.Second), func(o *LaneObservation) { o.ResultSeen = true }), cfg: lc, state: LaneRunning, reason: LaneEndNone},
		"result quiet 20s idle":       {obs: with(quietFor(20*time.Second), func(o *LaneObservation) { o.ResultSeen = true }), cfg: lc, state: LaneDone, reason: LaneEndIdle},
		"result with live task":       {obs: with(quietFor(time.Minute), func(o *LaneObservation) { o.ResultSeen = true; o.BackgroundTaskLive = true }), cfg: lc, state: LaneRunning, reason: LaneEndNone},
		"result and exited idle":      {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.ResultSeen = true; o.Exited = true }), cfg: lc, state: LaneDone, reason: LaneEndIdle},
		"session 5h59m running":       {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.Started = laneNow.Add(-6*time.Hour + time.Minute) }), cfg: lc, state: LaneRunning, reason: LaneEndNone},
		"session 6h cap":              {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.Started = laneNow.Add(-6 * time.Hour) }), cfg: lc, state: LaneDone, reason: LaneEndSessionCap},
		"exited without result crash": {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.Exited = true }), cfg: lc, state: LaneDone, reason: LaneEndCrash},
		"limit hit":                   {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.LimitHit = true }), cfg: lc, state: LaneLimited, reason: LaneEndLimit},
		"no event yet uses start":     {obs: with(quietFor(0), func(o *LaneObservation) { o.LastEvent = time.Time{}; o.Started = laneNow.Add(-15 * time.Minute) }), cfg: lc, state: LaneStalled, reason: LaneEndNone},

		// Precedence pairs: limit > crash > session cap > idle > stalled > running.
		"limit over crash": {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.LimitHit = true; o.Exited = true }), cfg: lc, state: LaneLimited, reason: LaneEndLimit},
		"crash over cap": {obs: with(quietFor(time.Second), func(o *LaneObservation) {
			o.Exited = true
			o.Started = laneNow.Add(-7 * time.Hour)
		}), cfg: lc, state: LaneDone, reason: LaneEndCrash},
		"cap over idle": {obs: with(quietFor(time.Minute), func(o *LaneObservation) {
			o.ResultSeen = true
			o.Started = laneNow.Add(-7 * time.Hour)
		}), cfg: lc, state: LaneDone, reason: LaneEndSessionCap},
		"idle over stalled": {obs: with(quietFor(20*time.Minute), func(o *LaneObservation) {
			o.ResultSeen = true
			o.JobVerdict = orchestration.JobStallStalled
		}), cfg: lc, state: LaneDone, reason: LaneEndIdle},
		"cap over stalled": {obs: with(quietFor(20*time.Minute), func(o *LaneObservation) { o.Started = laneNow.Add(-6 * time.Hour) }), cfg: lc, state: LaneDone, reason: LaneEndSessionCap},
	} {
		t.Run(name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			got := ClassifyLane(tc.obs, tc.cfg, laneNow)
			if got.State != tc.state || got.EndReason != tc.reason {
				t.Fatalf("ClassifyLane = %s/%s (%s), want %s/%s", got.State, got.EndReason, got.Detail, tc.state, tc.reason)
			}
			if got.State == LaneStalled && got.StalledFor <= 0 && tc.obs.JobVerdict != orchestration.JobStallStalled {
				t.Errorf("StalledFor = %v, want the quiet time", got.StalledFor)
			}
		})
	}
}

func TestSF_LN_04_LaneStatusConfigValidate(t *testing.T) {
	if err := laneTestConfig().Validate(); err != nil {
		t.Fatalf("configured bounds: %v", err)
	}
	// Plan 2360 line 34: the bounds are configuration, so a zero or negative
	// one is refused rather than replaced by a value written in code.
	for _, bad := range []time.Duration{0, -1} {
		for name, set := range map[string]func(*LaneStatusConfig){
			"stall":       func(c *LaneStatusConfig) { c.StallAfter = bad },
			"idle":        func(c *LaneStatusConfig) { c.IdleGrace = bad },
			"cap":         func(c *LaneStatusConfig) { c.SessionCap = bad },
			"kill resume": func(c *LaneStatusConfig) { c.KillResumeAfter = bad },
		} {
			cfg := laneTestConfig()
			set(&cfg)
			if err := cfg.Validate(); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("%s = %v: err = %v, want ErrInvalidInput", name, bad, err)
			}
		}
	}
	if err := (LaneStatusConfig{}).Validate(); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("zero config: err = %v, want ErrInvalidInput", err)
	}
}

// laneTestConfig is the configuration the tests classify against; the code
// has no defaults of its own (plan 2360 line 34).
func laneTestConfig() LaneStatusConfig {
	return LaneStatusConfig{StallAfter: 15 * time.Minute, IdleGrace: 20 * time.Second, SessionCap: 6 * time.Hour, KillResumeAfter: 10 * time.Minute}
}
