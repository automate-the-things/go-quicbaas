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

	for name, tc := range map[string]struct {
		obs    LaneObservation
		cfg    LaneStatusConfig
		state  LaneState
		reason LaneEndReason
	}{
		"fresh event running":         {obs: quietFor(time.Second), state: LaneRunning, reason: LaneEndNone},
		"quiet 14m59s running":        {obs: quietFor(15*time.Minute - time.Second), state: LaneRunning, reason: LaneEndNone},
		"quiet 15m stalled":           {obs: quietFor(15 * time.Minute), state: LaneStalled, reason: LaneEndNone},
		"quiet 15m with live task":    {obs: with(quietFor(15*time.Minute), func(o *LaneObservation) { o.BackgroundTaskLive = true }), state: LaneRunning, reason: LaneEndNone},
		"configured stall bound":      {obs: quietFor(5 * time.Minute), cfg: LaneStatusConfig{StallAfter: 5 * time.Minute}, state: LaneStalled, reason: LaneEndNone},
		"job verdict stalled":         {obs: with(quietFor(time.Minute), func(o *LaneObservation) { o.JobVerdict = orchestration.JobStallStalled }), state: LaneStalled, reason: LaneEndNone},
		"job verdict session_unknown": {obs: with(quietFor(time.Minute), func(o *LaneObservation) { o.JobVerdict = orchestration.JobStallSessionUnknown }), state: LaneRunning, reason: LaneEndNone},
		"job verdict idle":            {obs: with(quietFor(time.Minute), func(o *LaneObservation) { o.JobVerdict = orchestration.JobStallIdle }), state: LaneRunning, reason: LaneEndNone},
		"result quiet 19s running":    {obs: with(quietFor(19*time.Second), func(o *LaneObservation) { o.ResultSeen = true }), state: LaneRunning, reason: LaneEndNone},
		"result quiet 20s idle":       {obs: with(quietFor(20*time.Second), func(o *LaneObservation) { o.ResultSeen = true }), state: LaneDone, reason: LaneEndIdle},
		"result with live task":       {obs: with(quietFor(time.Minute), func(o *LaneObservation) { o.ResultSeen = true; o.BackgroundTaskLive = true }), state: LaneRunning, reason: LaneEndNone},
		"result and exited idle":      {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.ResultSeen = true; o.Exited = true }), state: LaneDone, reason: LaneEndIdle},
		"session 5h59m running":       {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.Started = laneNow.Add(-6*time.Hour + time.Minute) }), state: LaneRunning, reason: LaneEndNone},
		"session 6h cap":              {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.Started = laneNow.Add(-6 * time.Hour) }), state: LaneDone, reason: LaneEndSessionCap},
		"exited without result crash": {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.Exited = true }), state: LaneDone, reason: LaneEndCrash},
		"limit hit":                   {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.LimitHit = true }), state: LaneLimited, reason: LaneEndLimit},
		"no event yet uses start":     {obs: with(quietFor(0), func(o *LaneObservation) { o.LastEvent = time.Time{}; o.Started = laneNow.Add(-15 * time.Minute) }), state: LaneStalled, reason: LaneEndNone},

		// Precedence pairs: limit > crash > session cap > idle > stalled > running.
		"limit over crash": {obs: with(quietFor(time.Second), func(o *LaneObservation) { o.LimitHit = true; o.Exited = true }), state: LaneLimited, reason: LaneEndLimit},
		"crash over cap": {obs: with(quietFor(time.Second), func(o *LaneObservation) {
			o.Exited = true
			o.Started = laneNow.Add(-7 * time.Hour)
		}), state: LaneDone, reason: LaneEndCrash},
		"cap over idle": {obs: with(quietFor(time.Minute), func(o *LaneObservation) {
			o.ResultSeen = true
			o.Started = laneNow.Add(-7 * time.Hour)
		}), state: LaneDone, reason: LaneEndSessionCap},
		"idle over stalled": {obs: with(quietFor(20*time.Minute), func(o *LaneObservation) {
			o.ResultSeen = true
			o.JobVerdict = orchestration.JobStallStalled
		}), state: LaneDone, reason: LaneEndIdle},
		"cap over stalled": {obs: with(quietFor(20*time.Minute), func(o *LaneObservation) { o.Started = laneNow.Add(-6 * time.Hour) }), state: LaneDone, reason: LaneEndSessionCap},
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
	if err := (LaneStatusConfig{}).Validate(); err != nil {
		t.Fatalf("zero config: %v", err)
	}
	for name, cfg := range map[string]LaneStatusConfig{
		"stall":       {StallAfter: -1},
		"idle":        {IdleGrace: -1},
		"cap":         {SessionCap: -1},
		"kill resume": {KillResumeAfter: -1},
	} {
		if err := cfg.Validate(); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	got := LaneStatusConfig{}.resolved()
	want := LaneStatusConfig{StallAfter: 15 * time.Minute, IdleGrace: 20 * time.Second, SessionCap: 6 * time.Hour, KillResumeAfter: 10 * time.Minute}
	if got != want {
		t.Errorf("defaults = %+v, want %+v", got, want)
	}
}
