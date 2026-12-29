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

package orchestration

import (
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

func TestContainerRuntimeNotAvailableError(t *testing.T) {
	t.Run("Error", func(t *testing.T) {
		err := &container.ContainerRuntimeNotAvailableError{Message: "docker not found"}
		want := "container: runtime not available: docker not found"
		if got := err.Error(); got != want {
			t.Errorf("Error() = %q, want %q", got, want)
		}
	})

	t.Run("Unwrap", func(t *testing.T) {
		err := &container.ContainerRuntimeNotAvailableError{Message: "test"}
		if !errors.Is(err, container.ErrContainerRuntimeNotAvailable) {
			t.Error("errors.Is should match ErrContainerRuntimeNotAvailable")
		}
	})

	t.Run("NotOtherSentinel", func(t *testing.T) {
		err := &container.ContainerRuntimeNotAvailableError{Message: "test"}
		if errors.Is(err, container.ErrContainerStart) {
			t.Error("should not match ErrContainerStart")
		}
	})

	t.Run("As", func(t *testing.T) {
		var target *container.ContainerRuntimeNotAvailableError
		err := error(&container.ContainerRuntimeNotAvailableError{Message: "test msg"})
		if !errors.As(err, &target) {
			t.Fatal("errors.As failed")
		}
		if target.Message != "test msg" {
			t.Errorf("Message = %q, want %q", target.Message, "test msg")
		}
	})
}

func TestContainerStartError(t *testing.T) {
	t.Run("ErrorWithCause", func(t *testing.T) {
		// INVERTED (review 1330): the cause's captured output must NOT be
		// rendered. A container prints whatever it prints, and this string
		// reaches every %v — including, since #198, a forge issue comment.
		cause := &CommandError{Command: "docker", Op: "run", Output: "exit code 125"}
		err := &container.ContainerStartError{Image: "nginx:latest", Cause: cause}
		got := err.Error()
		if strings.Contains(got, "exit code 125") {
			t.Errorf("Error() = %q; the captured output must not be rendered", got)
		}
		for _, want := range []string{"nginx:latest", "docker run", "13 bytes of output withheld"} {
			if !strings.Contains(got, want) {
				t.Errorf("Error() = %q, want it to name %q", got, want)
			}
		}
	})

	t.Run("ErrorWithoutCause", func(t *testing.T) {
		err := &container.ContainerStartError{Image: "nginx:latest"}
		want := "container: start failed: nginx:latest"
		if got := err.Error(); got != want {
			t.Errorf("Error() = %q, want %q", got, want)
		}
	})

	t.Run("Unwrap", func(t *testing.T) {
		cause := &CommandError{Output: "fail"}
		err := &container.ContainerStartError{Image: "test", Cause: cause}
		if !errors.Is(err, container.ErrContainerStart) {
			t.Error("errors.Is should match ErrContainerStart")
		}
		var cmdErr *CommandError
		if !errors.As(err, &cmdErr) {
			t.Error("errors.As should find CommandError in cause")
		}
	})

	t.Run("UnwrapNoCause", func(t *testing.T) {
		err := &container.ContainerStartError{Image: "test"}
		errs := err.Unwrap()
		if len(errs) != 1 {
			t.Errorf("expected 1 error, got %d", len(errs))
		}
	})
}

func TestContainerStopError(t *testing.T) {
	t.Run("ErrorWithCause", func(t *testing.T) {
		// INVERTED (review 1330). See TestContainerStartError.
		cause := &CommandError{Command: "docker", Op: "stop", Output: "timeout"}
		err := &container.ContainerStopError{ContainerID: "abc123", Cause: cause}
		got := err.Error()
		if strings.Contains(got, "timeout") {
			t.Errorf("Error() = %q; the captured output must not be rendered", got)
		}
		if !strings.Contains(got, "abc123") || !strings.Contains(got, "7 bytes of output withheld") {
			t.Errorf("Error() = %q, want the container and the withheld size", got)
		}
	})

	t.Run("ErrorWithoutCause", func(t *testing.T) {
		err := &container.ContainerStopError{ContainerID: "abc123"}
		want := "container: stop failed: abc123"
		if got := err.Error(); got != want {
			t.Errorf("Error() = %q, want %q", got, want)
		}
	})

	t.Run("Unwrap", func(t *testing.T) {
		err := &container.ContainerStopError{ContainerID: "abc", Cause: &CommandError{Output: "x"}}
		if !errors.Is(err, container.ErrContainerStop) {
			t.Error("errors.Is should match ErrContainerStop")
		}
	})

	t.Run("UnwrapNoCause", func(t *testing.T) {
		err := &container.ContainerStopError{ContainerID: "abc"}
		errs := err.Unwrap()
		if len(errs) != 1 {
			t.Errorf("expected 1 error, got %d", len(errs))
		}
	})
}

func TestContainerNotFoundError(t *testing.T) {
	t.Run("Error", func(t *testing.T) {
		err := &container.ContainerNotFoundError{ContainerID: "missing-123"}
		want := "container: not found: missing-123"
		if got := err.Error(); got != want {
			t.Errorf("Error() = %q, want %q", got, want)
		}
	})

	t.Run("Unwrap", func(t *testing.T) {
		err := &container.ContainerNotFoundError{ContainerID: "x"}
		if !errors.Is(err, container.ErrContainerNotFound) {
			t.Error("errors.Is should match ErrContainerNotFound")
		}
	})

	t.Run("NotOtherSentinel", func(t *testing.T) {
		err := &container.ContainerNotFoundError{ContainerID: "x"}
		if errors.Is(err, container.ErrContainerStop) {
			t.Error("should not match ErrContainerStop")
		}
	})

	t.Run("As", func(t *testing.T) {
		var target *container.ContainerNotFoundError
		err := error(&container.ContainerNotFoundError{ContainerID: "abc"})
		if !errors.As(err, &target) {
			t.Fatal("errors.As failed")
		}
		if target.ContainerID != "abc" {
			t.Errorf("ContainerID = %q, want %q", target.ContainerID, "abc")
		}
	})
}

func TestContainerImagePullError(t *testing.T) {
	t.Run("ErrorWithCause", func(t *testing.T) {
		// INVERTED (review 1330). See TestContainerStartError.
		cause := &CommandError{Command: "docker", Op: "pull", Output: "manifest unknown"}
		err := &container.ContainerImagePullError{Image: "private/image:v1", Cause: cause}
		got := err.Error()
		if strings.Contains(got, "manifest unknown") {
			t.Errorf("Error() = %q; the captured output must not be rendered", got)
		}
		if !strings.Contains(got, "private/image:v1") || !strings.Contains(got, "16 bytes of output withheld") {
			t.Errorf("Error() = %q, want the image and the withheld size", got)
		}
	})

	t.Run("ErrorWithoutCause", func(t *testing.T) {
		err := &container.ContainerImagePullError{Image: "private/image:v1"}
		want := "container: image pull failed: private/image:v1"
		if got := err.Error(); got != want {
			t.Errorf("Error() = %q, want %q", got, want)
		}
	})

	t.Run("Unwrap", func(t *testing.T) {
		err := &container.ContainerImagePullError{Image: "test", Cause: &CommandError{Output: "x"}}
		if !errors.Is(err, container.ErrContainerImagePull) {
			t.Error("errors.Is should match ErrContainerImagePull")
		}
	})

	t.Run("UnwrapNoCause", func(t *testing.T) {
		err := &container.ContainerImagePullError{Image: "test"}
		errs := err.Unwrap()
		if len(errs) != 1 {
			t.Errorf("expected 1 error, got %d", len(errs))
		}
	})
}

func TestContainerInteractiveStartError(t *testing.T) {
	t.Run("ErrorWithOperationAndCause", func(t *testing.T) {
		// INVERTED (review 1330). See TestContainerStartError.
		cause := &CommandError{Command: "docker", Op: "run", Output: "pipe broken"}
		err := &container.ContainerInteractiveStartError{
			Image:     "quicbaas-agent:latest",
			Operation: "stdin-pipe",
			Cause:     cause,
		}
		got := err.Error()
		if strings.Contains(got, "pipe broken") {
			t.Errorf("Error() = %q; the captured output must not be rendered", got)
		}
		if !strings.Contains(got, "stdin-pipe") || !strings.Contains(got, "11 bytes of output withheld") {
			t.Errorf("Error() = %q, want the operation and the withheld size", got)
		}
	})

	t.Run("ErrorWithOperationNoCause", func(t *testing.T) {
		err := &container.ContainerInteractiveStartError{
			Image:     "quicbaas-agent:latest",
			Operation: "start",
		}
		want := "container: interactive start failed: quicbaas-agent:latest: start"
		if got := err.Error(); got != want {
			t.Errorf("Error() = %q, want %q", got, want)
		}
	})

	t.Run("ErrorImageOnly", func(t *testing.T) {
		err := &container.ContainerInteractiveStartError{
			Image: "quicbaas-agent:latest",
		}
		want := "container: interactive start failed: quicbaas-agent:latest"
		if got := err.Error(); got != want {
			t.Errorf("Error() = %q, want %q", got, want)
		}
	})

	t.Run("UnwrapWithCause", func(t *testing.T) {
		cause := &CommandError{Output: "fail"}
		err := &container.ContainerInteractiveStartError{
			Image:     "test",
			Operation: "start",
			Cause:     cause,
		}
		if !errors.Is(err, container.ErrContainerInteractiveStart) {
			t.Error("errors.Is should match ErrContainerInteractiveStart")
		}
		var cmdErr *CommandError
		if !errors.As(err, &cmdErr) {
			t.Error("errors.As should find CommandError in cause")
		}
	})

	t.Run("UnwrapNoCause", func(t *testing.T) {
		err := &container.ContainerInteractiveStartError{Image: "test", Operation: "start"}
		errs := err.Unwrap()
		if len(errs) != 1 {
			t.Errorf("expected 1 error, got %d", len(errs))
		}
	})

	t.Run("NotOtherSentinel", func(t *testing.T) {
		err := &container.ContainerInteractiveStartError{Image: "test"}
		if errors.Is(err, container.ErrContainerStart) {
			t.Error("should not match ErrContainerStart")
		}
	})

	t.Run("As", func(t *testing.T) {
		var target *container.ContainerInteractiveStartError
		err := error(&container.ContainerInteractiveStartError{
			Image:     "my-image",
			Operation: "stdout-pipe",
		})
		if !errors.As(err, &target) {
			t.Fatal("errors.As failed")
		}
		if target.Image != "my-image" {
			t.Errorf("Image = %q, want %q", target.Image, "my-image")
		}
		if target.Operation != "stdout-pipe" {
			t.Errorf("Operation = %q, want %q", target.Operation, "stdout-pipe")
		}
	})
}
