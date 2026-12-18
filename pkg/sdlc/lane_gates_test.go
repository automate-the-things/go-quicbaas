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
	"errors"
	"testing"
)

var lgRepo = RepoRef{Owner: "acme", Repo: "widgets"}

// TestSF_LN_02_EpicCheck: a row whose epic has an open PR from the epic
// branch of the repository itself launches on that PR's head branch; every
// other row launches on its own branch.
func TestSF_LN_02_EpicCheck(t *testing.T) {
	const rowBranch = "issue/41-row-work"
	epic := &IssueRef{Number: 40, Title: "Lane gates"}
	epicHead, err := EpicBranch(*epic)
	if err != nil {
		t.Fatalf("EpicBranch: %v", err)
	}
	open := ForgePullRequest{Number: 7, State: "open", HeadRef: epicHead, HeadRepo: lgRepo}
	fork := open
	fork.Number = 8
	fork.HeadRepo = RepoRef{Owner: "someone", Repo: "widgets"}
	merged := open
	merged.Number = 9
	merged.State = "closed"
	merged.Merged = true
	other := ForgePullRequest{Number: 10, State: "open", HeadRef: "issue/99-other", HeadRepo: lgRepo}

	tests := []struct {
		name  string
		epic  *IssueRef
		pulls []ForgePullRequest
		want  string
	}{
		{name: "no epic", epic: nil, pulls: []ForgePullRequest{open}, want: rowBranch},
		{name: "epic without PR", epic: epic, pulls: []ForgePullRequest{other}, want: rowBranch},
		{name: "epic with open PR", epic: epic, pulls: []ForgePullRequest{other, open}, want: epicHead},
		{name: "fork PR same name", epic: epic, pulls: []ForgePullRequest{fork}, want: rowBranch},
		{name: "merged epic PR", epic: epic, pulls: []ForgePullRequest{merged}, want: rowBranch},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := laneLaunchBranch(lgRepo, tc.epic, rowBranch, tc.pulls)
			if err != nil {
				t.Fatalf("laneLaunchBranch: %v", err)
			}
			if got != tc.want {
				t.Fatalf("branch = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("unnamed epic refused", func(t *testing.T) {
		_, err := laneLaunchBranch(lgRepo, &IssueRef{Number: 0}, rowBranch, nil)
		var invalid *InvalidInputError
		if !errors.As(err, &invalid) {
			t.Fatalf("err = %v, want *InvalidInputError", err)
		}
	})
}
