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

package orchestration

import (
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/container/execruntime"
)

const removeTestID = "quicbaas-acp-607f30739433edd7"

// TestContainerRemovalOutcome_AContainerAlreadyGoneIsDone pins that a session
// teardown reads a runtime's not-found answer as success.
func TestContainerRemovalOutcome_AContainerAlreadyGoneIsDone(t *testing.T) {
	if got := containerRemovalOutcome(removeTestID, &container.ContainerNotFoundError{ContainerID: removeTestID}); got != nil {
		t.Fatalf("teardown outcome = %v, want success for a container already gone", got)
	}
}

// TestContainerRemovalOutcome_KeepsATypedFailureWrappedOnce pins that the
// session teardown does not wrap a ContainerStopError a second time ("stop
// failed: X: stop failed: X") and renders none of the runtime's output.
func TestContainerRemovalOutcome_KeepsATypedFailureWrappedOnce(t *testing.T) {
	err := containerRemovalOutcome(removeTestID, &container.ContainerStopError{
		ContainerID: removeTestID,
		Cause:       &execruntime.CommandError{Command: execruntime.RuntimeDocker, Op: "rm", Output: "Error response from daemon: permission denied"},
	})
	if !errors.Is(err, container.ErrContainerStop) {
		t.Fatalf("outcome = %v, want ErrContainerStop", err)
	}
	var cmdErr *execruntime.CommandError
	if !errors.As(err, &cmdErr) || cmdErr.Op != "rm" {
		t.Fatalf("outcome = %v, want the rm CommandError as its cause", err)
	}
	if n := strings.Count(err.Error(), container.ErrContainerStop.Error()); n != 1 {
		t.Fatalf("Error() = %q names %q %d times, want once", err.Error(), container.ErrContainerStop.Error(), n)
	}
	if strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("Error() = %q renders the runtime's output", err.Error())
	}
}

// TestContainerRemovalOutcome_WrapsAForeignErrorOnce pins that an error that
// is not already a ContainerStopError is wrapped, once.
func TestContainerRemovalOutcome_WrapsAForeignErrorOnce(t *testing.T) {
	cause := errors.New("transport closed")
	err := containerRemovalOutcome(removeTestID, cause)
	if !errors.Is(err, container.ErrContainerStop) || !errors.Is(err, cause) {
		t.Fatalf("outcome = %v, want ErrContainerStop wrapping the cause", err)
	}
}
