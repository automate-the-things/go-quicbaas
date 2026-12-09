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
		{name: "three seats take three", policy: LanePolicy{Seats: 3}, ready: ready(5, 4, 3, 2), want: []int{5, 4, 3}},
		{name: "free seats filled in ranked order", policy: LanePolicy{Seats: 4}, running: seats(9), ready: ready(7, 1, 8, 2), want: []int{7, 1, 8}},
		{name: "full seats start nothing", policy: LanePolicy{Seats: 3}, running: seats(1, 2, 3), ready: ready(4, 5), want: nil},
		{name: "over-full seats start nothing", policy: LanePolicy{Seats: 1}, running: seats(1, 2), ready: ready(4), want: nil},
		{name: "running issue not started twice", policy: LanePolicy{Seats: 3}, running: seats(4), ready: ready(4, 5, 6, 7), want: []int{5, 6}},
		{name: "duplicate ready issue taken once", policy: LanePolicy{Seats: 3}, ready: ready(5, 5, 6), want: []int{5, 6}},
		{name: "no ready work", policy: LanePolicy{Seats: 3}, ready: nil, want: nil},
		{name: "no seat count refills nothing", ready: ready(5, 4), want: nil},
		{name: "negative seat count refills nothing", policy: LanePolicy{Seats: -1}, ready: ready(5, 4), want: nil},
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

	t.Run("validate", func(t *testing.T) {
		routing := LaneRouting{SizeLabelPrefix: "size/"}
		for _, tc := range []struct {
			name    string
			policy  LanePolicy
			wantErr bool
		}{
			{name: "zero seats refused: no default", policy: LanePolicy{Seats: 0, Routing: routing}, wantErr: true},
			{name: "negative seats refused", policy: LanePolicy{Seats: -1, Routing: routing}, wantErr: true},
			{name: "bad routing refused", policy: LanePolicy{Seats: 2, Routing: LaneRouting{SizeLabelPrefix: "size/", Routes: []LaneRoute{{Labels: []string{"bug"}}}}}, wantErr: true},
			{name: "blank size prefix refused", policy: LanePolicy{Seats: 2}, wantErr: true},
			{name: "seats and routing accepted", policy: LanePolicy{Seats: 2, Routing: routing}},
		} {
			err := tc.policy.Validate()
			if tc.wantErr && !errors.Is(err, ErrInvalidInput) {
				t.Errorf("%s: err = %v, want ErrInvalidInput", tc.name, err)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("%s: valid policy refused: %v", tc.name, err)
			}
		}
	})
}
