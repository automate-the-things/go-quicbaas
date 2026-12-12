package sdlc

import (
	"errors"
	"testing"
	"time"
)

func stalledFor(d time.Duration) LaneStatus {
	return LaneStatus{State: LaneStalled, EndReason: LaneEndNone, StalledFor: d}
}

func TestSF_LN_05_KillAndResumeAStuckLane(t *testing.T) {
	obs := quietFor(20 * time.Minute)
	lc, rcfg := laneTestConfig(), laneTestRecovery()
	kill3 := laneTestConfig()
	kill3.KillResumeAfter = 3 * time.Minute
	max3 := laneTestRecovery()
	max3.MaxRecoveries = 3
	for name, tc := range map[string]struct {
		st         LaneStatus
		recoveries int
		cfg        LaneStatusConfig
		rc         LaneRecoveryConfig
		want       LaneRecoveryAction
	}{
		"stuck 9m59s waits":         {st: stalledFor(10*time.Minute - time.Second), cfg: lc, rc: rcfg, want: LaneRecoveryWait},
		"stuck 10m kill and resume": {st: stalledFor(10 * time.Minute), cfg: lc, rc: rcfg, want: LaneRecoveryKillAndResume},
		"stuck 15m kill and resume": {st: stalledFor(15 * time.Minute), recoveries: 1, cfg: lc, rc: rcfg, want: LaneRecoveryKillAndResume},
		"configured bound":          {st: stalledFor(3 * time.Minute), cfg: kill3, rc: rcfg, want: LaneRecoveryKillAndResume},
		"recoveries used up":        {st: stalledFor(15 * time.Minute), recoveries: 2, cfg: lc, rc: rcfg, want: LaneRecoveryEscalate},
		"configured max":            {st: stalledFor(15 * time.Minute), recoveries: 2, cfg: lc, rc: max3, want: LaneRecoveryKillAndResume},
		"running needs nothing":     {st: LaneStatus{State: LaneRunning, EndReason: LaneEndNone}, recoveries: 9, cfg: lc, rc: rcfg, want: LaneRecoveryNone},
		"idle needs nothing":        {st: LaneStatus{State: LaneDone, EndReason: LaneEndIdle}, cfg: lc, rc: rcfg, want: LaneRecoveryNone},
		"limited needs nothing":     {st: LaneStatus{State: LaneLimited, EndReason: LaneEndLimit}, cfg: lc, rc: rcfg, want: LaneRecoveryNone},
	} {
		t.Run(name, func(t *testing.T) {
			got := PlanLaneRecovery(tc.st, obs, tc.recoveries, tc.cfg, tc.rc)
			if got.Action != tc.want {
				t.Fatalf("PlanLaneRecovery = %s (%s), want %s", got.Action, got.Reason, tc.want)
			}
			if got.Action == LaneRecoveryKillAndResume && got.ResumeFrom != obs.BranchTip {
				t.Errorf("ResumeFrom = %q, want %q", got.ResumeFrom, obs.BranchTip)
			}
		})
	}
}

func TestSF_LN_06_ResumeACrashedLaneFromItsBranch(t *testing.T) {
	crash := LaneStatus{State: LaneDone, EndReason: LaneEndCrash}
	capped := LaneStatus{State: LaneDone, EndReason: LaneEndSessionCap}
	noTip := quietFor(time.Second)
	noTip.BranchTip = ""
	for name, tc := range map[string]struct {
		st         LaneStatus
		obs        LaneObservation
		recoveries int
		want       LaneRecoveryAction
		from       string
	}{
		"crash resumes from tip":      {st: crash, obs: quietFor(time.Second), want: LaneRecoveryResumeFromBranch, from: "abc123"},
		"session cap resumes":         {st: capped, obs: quietFor(time.Second), recoveries: 1, want: LaneRecoveryResumeFromBranch, from: "abc123"},
		"crash with no tip escalates": {st: crash, obs: noTip, want: LaneRecoveryEscalate},
		"stuck with no tip escalates": {st: stalledFor(time.Hour), obs: noTip, want: LaneRecoveryEscalate},
		"crash recoveries used up":    {st: crash, obs: quietFor(time.Second), recoveries: 2, want: LaneRecoveryEscalate},
	} {
		t.Run(name, func(t *testing.T) {
			got := PlanLaneRecovery(tc.st, tc.obs, tc.recoveries, laneTestConfig(), laneTestRecovery())
			if got.Action != tc.want || got.ResumeFrom != tc.from {
				t.Fatalf("PlanLaneRecovery = %s from %q (%s), want %s from %q", got.Action, got.ResumeFrom, got.Reason, tc.want, tc.from)
			}
		})
	}
}

func TestSF_LN_06_LaneRecoveryConfigValidate(t *testing.T) {
	if err := laneTestRecovery().Validate(); err != nil {
		t.Fatalf("configured limit: %v", err)
	}
	// Plan 2360 line 34: the recovery limit is configuration, so a zero or
	// negative one is refused rather than replaced by a value written in code.
	for _, bad := range []int{0, -1} {
		if err := (LaneRecoveryConfig{MaxRecoveries: bad}).Validate(); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("MaxRecoveries = %d: err = %v, want ErrInvalidInput", bad, err)
		}
	}
}

// laneTestRecovery is the recovery configuration the tests plan against; the
// code has no default limit of its own (plan 2360 line 34).
func laneTestRecovery() LaneRecoveryConfig {
	return LaneRecoveryConfig{MaxRecoveries: 2}
}
