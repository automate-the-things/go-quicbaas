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

package container

import (
	"strings"
	"testing"
)

// =============================================================================
// A container's exit is the evidence of a worker crash — go-quicbaas#1064
// =============================================================================
//
// A container stream that closes is either the worker exiting non-zero (a
// crash, the work's) or its transport being lost (the fleet's). These pin the
// evidence that tells them apart: the exit the runtime actually reported.

func TestContainerExit_WorkerCrashed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		exit ContainerExit
		want bool
	}{
		{"unknown exit is not a crash", ContainerExit{}, false},
		{"unknown exit ignores a stale code", ContainerExit{Code: 1}, false},
		{"clean exit is not a crash", ContainerExit{Known: true, Code: 0}, false},
		{"the runtime's own failure is not the worker's", ContainerExit{Known: true, Code: 125}, false},
		{"a non-zero worker exit is a crash", ContainerExit{Known: true, Code: 1}, true},
		{"a signalled container status is the worker's", ContainerExit{Known: true, Code: 137}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.exit.WorkerCrashed(); got != tc.want {
				t.Errorf("WorkerCrashed(%+v) = %v, want %v", tc.exit, got, tc.want)
			}
			closed := &ContainerStreamClosedError{ContainerID: "c0ffee", Image: "img", Operation: "prompt", Exit: tc.exit}
			if got := closed.WorkerCrashed(); got != tc.want {
				t.Errorf("ContainerStreamClosedError.WorkerCrashed = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestContainerStreamClosedError_NamesOnlyAKnownExitCode(t *testing.T) {
	t.Parallel()
	unknown := &ContainerStreamClosedError{Image: "img", Operation: "prompt"}
	if strings.Contains(unknown.Error(), "exit code") {
		t.Errorf("an unknown exit was reported as a code: %q", unknown.Error())
	}
	known := &ContainerStreamClosedError{Image: "img", Operation: "prompt", Exit: ContainerExit{Known: true, Code: 3}}
	if !strings.Contains(known.Error(), "(exit code 3)") {
		t.Errorf("error %q does not name the exit code", known.Error())
	}
}
