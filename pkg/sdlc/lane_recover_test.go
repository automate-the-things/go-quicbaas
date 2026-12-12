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
	for name, tc := range map[string]struct {
		st         LaneStatus
		recoveries int
		cfg        LaneStatusConfig
		rc         LaneRecoveryConfig
		want       LaneRecoveryAction
	}{
		"stuck 9m59s waits":         {st: stalledFor(10*time.Minute - time.Second), want: LaneRecoveryWait},
		"stuck 10m kill and resume": {st: stalledFor(10 * time.Minute), want: LaneRecoveryKillAndResume},
		"stuck 15m kill and resume": {st: stalledFor(15 * time.Minute), recoveries: 1, want: LaneRecoveryKillAndResume},
		"configured bound":          {st: stalledFor(3 * time.Minute), cfg: LaneStatusConfig{KillResumeAfter: 3 * time.Minute}, want: LaneRecoveryKillAndResume},
		"recoveries used up":        {st: stalledFor(15 * time.Minute), recoveries: 2, want: LaneRecoveryEscalate},
		"configured max":            {st: stalledFor(15 * time.Minute), recoveries: 2, rc: LaneRecoveryConfig{MaxRecoveries: 3}, want: LaneRecoveryKillAndResume},
		"running needs nothing":     {st: LaneStatus{State: LaneRunning, EndReason: LaneEndNone}, recoveries: 9, want: LaneRecoveryNone},
		"idle needs nothing":        {st: LaneStatus{State: LaneDone, EndReason: LaneEndIdle}, want: LaneRecoveryNone},
		"limited needs nothing":     {st: LaneStatus{State: LaneLimited, EndReason: LaneEndLimit}, want: LaneRecoveryNone},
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
			got := PlanLaneRecovery(tc.st, tc.obs, tc.recoveries, LaneStatusConfig{}, LaneRecoveryConfig{})
			if got.Action != tc.want || got.ResumeFrom != tc.from {
				t.Fatalf("PlanLaneRecovery = %s from %q (%s), want %s from %q", got.Action, got.ResumeFrom, got.Reason, tc.want, tc.from)
			}
		})
	}
}

func TestSF_LN_06_LaneRecoveryConfigValidate(t *testing.T) {
	if err := (LaneRecoveryConfig{}).Validate(); err != nil {
		t.Fatalf("zero config: %v", err)
	}
	if err := (LaneRecoveryConfig{MaxRecoveries: -1}).Validate(); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("negative: err = %v, want ErrInvalidInput", err)
	}
	if got := (LaneRecoveryConfig{}).maxRecoveries(); got != DefaultLaneMaxRecoveries {
		t.Errorf("default max = %d, want %d", got, DefaultLaneMaxRecoveries)
	}
}
