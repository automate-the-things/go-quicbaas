package sdlc

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
)

// fakeIssues answers GetIssue from a map of issue states; a number in fail
// errors and a number in neither is not found.
type fakeIssues struct {
	states map[int]string
	fail   map[int]error
}

func (f *fakeIssues) GetIssue(_ context.Context, _ RepoRef, number int) (*ForgeIssue, error) {
	if err := f.fail[number]; err != nil {
		return nil, err
	}
	state, ok := f.states[number]
	if !ok {
		return nil, &NotFoundError{Entity: "issue", ID: strconv.Itoa(number)}
	}
	return &ForgeIssue{Number: number, State: state}, nil
}

func TestSF_MR_06_ConfirmIssuesClosed(t *testing.T) {
	repo := RepoRef{Owner: "acme", Repo: "api"}
	issues := &fakeIssues{states: map[int]string{1: "closed", 2: "closed", 3: "open"}}
	cases := []struct {
		name                  string
		numbers               []int
		closed, open, missing []int
		all                   bool
	}{
		{name: "all closed", numbers: []int{1, 2}, closed: []int{1, 2}, all: true},
		{name: "one left open", numbers: []int{1, 3}, closed: []int{1}, open: []int{3}},
		{name: "missing issue", numbers: []int{2, 9}, closed: []int{2}, missing: []int{9}},
		{name: "empty list", numbers: nil, all: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ConfirmIssuesClosed(context.Background(), issues, repo, tc.numbers)
			if err != nil {
				t.Fatalf("ConfirmIssuesClosed: %v", err)
			}
			if !slices.Equal(got.Closed, tc.closed) || !slices.Equal(got.Open, tc.open) ||
				!slices.Equal(got.Missing, tc.missing) || got.AllClosed != tc.all {
				t.Fatalf("report = %+v, want closed %v open %v missing %v all %v",
					got, tc.closed, tc.open, tc.missing, tc.all)
			}
		})
	}
}

func TestSF_MR_06_ConfirmIssuesClosedReadError(t *testing.T) {
	boom := errors.New("forge unavailable")
	issues := &fakeIssues{states: map[int]string{1: "closed"}, fail: map[int]error{2: boom}}
	got, err := ConfirmIssuesClosed(context.Background(), issues, RepoRef{Owner: "acme", Repo: "api"}, []int{1, 2})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the read error", err)
	}
	if got.AllClosed {
		t.Fatalf("report = %+v; a read error is never all closed", got)
	}
}

func TestSF_MR_06_ConfirmIssuesClosedNoReader(t *testing.T) {
	if _, err := ConfirmIssuesClosed(context.Background(), nil, RepoRef{}, []int{1}); err == nil {
		t.Fatal("ConfirmIssuesClosed with no reader: want an error")
	}
}
