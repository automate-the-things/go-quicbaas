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
	"errors"
	"strings"
	"testing"
)

// =============================================================================
// Harness
// =============================================================================

// execCanary is a value shaped like the credential an exec carries — the
// forge token the delivery's push authenticates with. Every assertion below
// that mentions it is "this string must not appear where a local unprivileged
// user, or a log reader, can see it".
const execCanary = "ghp-EXEC-LEAK-CANARY-0123456789"

// =============================================================================
// ExecSpec.Validate
// =============================================================================

// TestExecSpec_Validate covers the commands that cannot be run at all. The
// environment cases matter for the same reason they do at launch: the spec's
// environment is written to a line-oriented --env-file, so an entry that file
// cannot carry has to be refused before one is written.
func TestExecSpec_Validate(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		spec    *ExecSpec
		wantErr bool
	}{
		{name: "PlainCommand", spec: &ExecSpec{Cmd: []string{"git", "push"}}},
		{
			name: "FullSpec",
			spec: &ExecSpec{
				Cmd:     []string{"git", "commit", "-m", "subject"},
				Env:     map[string]string{"GIT_TOKEN": execCanary},
				WorkDir: "/workspace",
				Stdin:   []byte("body"),
			},
		},
		{name: "NilSpec", spec: nil, wantErr: true},
		{name: "NilCmd", spec: &ExecSpec{}, wantErr: true},
		{name: "EmptyCmd", spec: &ExecSpec{Cmd: []string{}}, wantErr: true},
		{name: "BlankEntryPoint", spec: &ExecSpec{Cmd: []string{"  "}}, wantErr: true},
		{
			name:    "EnvValueWithNewline",
			spec:    &ExecSpec{Cmd: []string{"git"}, Env: map[string]string{"T": execCanary + "\nINJECTED=1"}},
			wantErr: true,
		},
		{
			name:    "EnvNameWithEquals",
			spec:    &ExecSpec{Cmd: []string{"git"}, Env: map[string]string{"A=B": "x"}},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := tc.spec.Validate()
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}
				return
			}
			var validErr *InputValidationError
			if !errors.As(err, &validErr) {
				t.Fatalf("Validate() error = %T (%v), want *InputValidationError", err, err)
			}
			if strings.Contains(err.Error(), execCanary) {
				t.Errorf("the rejection message quoted the credential: %v", err)
			}
		})
	}
}

// =============================================================================
// ExecResult
// =============================================================================

// TestExecResult_SucceededAndOutput pins the two readings of a result a caller
// makes: whether the command agreed, and the one-line answer it gave. Both
// must tolerate a nil result, because an Exec that errored returns one.
func TestExecResult_SucceededAndOutput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		result    *ExecResult
		succeeded bool
		output    string
	}{
		{name: "NilResult", result: nil},
		{name: "CleanExit", result: &ExecResult{}, succeeded: true},
		{
			name:      "AnswerIsTrimmed",
			result:    &ExecResult{Stdout: "  6f2c1ab\n"},
			succeeded: true,
			output:    "6f2c1ab",
		},
		{
			name:   "NonZeroExitStillCarriesItsAnswer",
			result: &ExecResult{ExitCode: 1, Stdout: "no\n", Stderr: "fatal: bad revision"},
			output: "no",
		},
		{name: "NegativeExitIsNotSuccess", result: &ExecResult{ExitCode: -1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.result.Succeeded(); got != tc.succeeded {
				t.Errorf("Succeeded() = %v, want %v", got, tc.succeeded)
			}
			if got := tc.result.Output(); got != tc.output {
				t.Errorf("Output() = %q, want %q", got, tc.output)
			}
		})
	}
}
