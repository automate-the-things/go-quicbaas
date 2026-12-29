// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package execruntime

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// TestExecContainerRuntime_ExitCode reads a container's exit from the
// engine's inspect: an exited container answers its code, a running one
// has not exited, and a gone one is ContainerNotFoundError, never exited 0.
func TestExecContainerRuntime_ExitCode(t *testing.T) {
	cases := []struct {
		name       string
		result     imageCommandResult
		wantCode   int
		wantExited bool
		wantErr    func(error) bool
	}{
		{name: "exited non-zero", result: imageCommandResult{Stdout: "exited 3\n"}, wantCode: 3, wantExited: true},
		{name: "exited zero", result: imageCommandResult{Stdout: "exited 0\n"}, wantExited: true},
		{name: "podman stopped", result: imageCommandResult{Stdout: "stopped 7\n"}, wantCode: 7, wantExited: true},
		{name: "running", result: imageCommandResult{Stdout: "running 0\n"}},
		{name: "gone", result: imageCommandResult{ExitCode: 1, Stderr: "Error: No such container: qbsvc-x"},
			wantErr: func(err error) bool { var nf *container.ContainerNotFoundError; return errors.As(err, &nf) }},
		{name: "engine failure", result: imageCommandResult{ExitCode: 1, Stderr: "Cannot connect to the Docker daemon"},
			wantErr: func(err error) bool { var te *container.TransportError; return errors.As(err, &te) }},
		{name: "unknown state", result: imageCommandResult{Stdout: "sideways 0\n"},
			wantErr: func(err error) bool { var te *container.TransportError; return errors.As(err, &te) }},
		{name: "unreadable", result: imageCommandResult{Stdout: "exited\n"},
			wantErr: func(err error) bool { var te *container.TransportError; return errors.As(err, &te) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var args []string
			rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t),
				runImageCommand: func(_ context.Context, _ string, cmd imageCommand) (imageCommandResult, error) {
					args = cmd.Args
					return tc.result, nil
				}}
			code, exited, err := rt.ExitCode(context.Background(), "qbsvc-x")
			if tc.wantErr != nil {
				if err == nil || !tc.wantErr(err) {
					t.Fatalf("ExitCode error = %v, want the typed refusal", err)
				}
				if exited {
					t.Fatal("ExitCode reported an exit along with its error")
				}
				return
			}
			if err != nil {
				t.Fatalf("ExitCode: %v", err)
			}
			if code != tc.wantCode || exited != tc.wantExited {
				t.Fatalf("ExitCode = (%d, %v), want (%d, %v)", code, exited, tc.wantCode, tc.wantExited)
			}
			if got := strings.Join(args, " "); !strings.HasSuffix(got, " qbsvc-x") || !strings.HasPrefix(got, "container inspect") {
				t.Fatalf("inspect args = %q", got)
			}
		})
	}
	if _, _, err := (&ExecContainerRuntime{command: RuntimeDocker}).ExitCode(context.Background(), ""); err == nil {
		t.Fatal("ExitCode of an empty container id was not refused")
	}
}
