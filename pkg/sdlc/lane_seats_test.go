package sdlc

import (
	"errors"
	"slices"
	"testing"
)

func TestSF_LN_03_RefillSeatsFromRankedReadyWork(t *testing.T) {
	ready := func(numbers ...int) []OpenIssue {
		out := make([]OpenIssue, len(numbers))
		for i, n := range numbers {
			out[i] = OpenIssue{Number: n}
		}
		return out
	}
	seats := func(numbers ...int) []LaneSeat {
		out := make([]LaneSeat, len(numbers))
		for i, n := range numbers {
			out[i] = LaneSeat{Issue: n, Lane: "l"}
		}
		return out
	}
	tests := []struct {
		name    string
		policy  LanePolicy
		running []LaneSeat
		ready   []OpenIssue
		want    []int
	}{
		{name: "zero seats takes three", ready: ready(5, 4, 3, 2), want: []int{5, 4, 3}},
		{name: "free seats filled in ranked order", policy: LanePolicy{Seats: 4}, running: seats(9), ready: ready(7, 1, 8, 2), want: []int{7, 1, 8}},
		{name: "full seats start nothing", running: seats(1, 2, 3), ready: ready(4, 5), want: nil},
		{name: "over-full seats start nothing", policy: LanePolicy{Seats: 1}, running: seats(1, 2), ready: ready(4), want: nil},
		{name: "running issue not started twice", running: seats(4), ready: ready(4, 5, 6, 7), want: []int{5, 6}},
		{name: "duplicate ready issue taken once", ready: ready(5, 5, 6), want: []int{5, 6}},
		{name: "no ready work", ready: nil, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []int
			for _, issue := range RefillSeats(tt.policy, tt.running, tt.ready) {
				got = append(got, issue.Number)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("refill = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("effective seats", func(t *testing.T) {
		if got := (LanePolicy{}).EffectiveSeats(); got != DefaultLaneSeats || DefaultLaneSeats != 3 {
			t.Fatalf("default seats = %d, want 3", got)
		}
		if got := (LanePolicy{Seats: 5}).EffectiveSeats(); got != 5 {
			t.Fatalf("seats = %d, want 5", got)
		}
	})

	t.Run("validate", func(t *testing.T) {
		if err := (LanePolicy{Seats: -1}).Validate(); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("negative seats: err = %v, want ErrInvalidInput", err)
		}
		bad := LanePolicy{Routing: LaneRouting{Routes: []LaneRoute{{Labels: []string{"bug"}}}}}
		if err := bad.Validate(); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("bad routing: err = %v, want ErrInvalidInput", err)
		}
		if err := (LanePolicy{Seats: 2}).Validate(); err != nil {
			t.Fatalf("valid policy refused: %v", err)
		}
	})
}
