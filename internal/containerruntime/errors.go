// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package containerruntime

import "errors"

var (
	// ErrPodmanNotAvailable is returned when the Podman service is not available.
	ErrPodmanNotAvailable = errors.New("podman service not available")

	// ErrContainerNotFound is returned when a container cannot be found.
	ErrContainerNotFound = errors.New("container not found")

	// ErrContainerAlreadyExists is returned when creating a container that already exists.
	ErrContainerAlreadyExists = errors.New("container already exists")

	// ErrContainerNotRunning is returned when attempting an operation on a stopped container.
	ErrContainerNotRunning = errors.New("container is not running")

	// ErrContainerAlreadyRunning is returned when attempting to start an already running container.
	ErrContainerAlreadyRunning = errors.New("container is already running")

	// ErrImageNotFound is returned when an image cannot be found.
	ErrImageNotFound = errors.New("image not found")

	// ErrImagePullFailed is returned when an image pull operation fails.
	ErrImagePullFailed = errors.New("image pull failed")

	// ErrInvalidContainerConfig is returned when container configuration is invalid.
	ErrInvalidContainerConfig = errors.New("invalid container configuration")

	// ErrConnectionFailed is returned when connection to Podman socket fails.
	ErrConnectionFailed = errors.New("connection to podman socket failed")

	// ErrTimeout is returned when an operation times out.
	ErrTimeout = errors.New("operation timeout")

	// ErrClientNotConnected is returned when the client is not connected.
	ErrClientNotConnected = errors.New("client not connected")

	// ErrInvalidSocketPath is returned when the socket path is invalid.
	ErrInvalidSocketPath = errors.New("invalid socket path")

	// ErrAttestationFailed is returned when container attestation fails.
	ErrAttestationFailed = errors.New("container attestation failed")

	// ErrTPMNotAvailable is returned when TPM device is not available.
	ErrTPMNotAvailable = errors.New("TPM device not available")

	// ErrContainerExecFailed is returned when container exec fails.
	ErrContainerExecFailed = errors.New("container exec failed")

	// ErrNilConfig is returned when a nil configuration is provided.
	ErrNilConfig = errors.New("configuration is nil")

	// ErrNilLogger is returned when a nil logger is provided.
	ErrNilLogger = errors.New("logger is nil")

	// ErrOCIRuntimeNotFound is returned when the configured OCI runtime
	// binary cannot be found in the system PATH.
	ErrOCIRuntimeNotFound = errors.New("OCI runtime not found")

	// ErrRuntimeRequiresLinuxCgo is returned by NewRuntime in a build that
	// lacks the in-process container backends: they need linux, cgo and the
	// containers_image_openpgp and exclude_graphdriver_btrfs build tags.
	ErrRuntimeRequiresLinuxCgo = errors.New("container runtime requires a linux cgo build")

	// ErrContainerRunning is returned when removing a running container
	// without force.
	ErrContainerRunning = errors.New("container is running")

	// ErrContainerExited is returned when starting a container whose init
	// process has already run and exited.
	ErrContainerExited = errors.New("container has already exited")

	// ErrInvalidUser is returned when a container user resolves to an ID
	// outside the uint32 range.
	ErrInvalidUser = errors.New("invalid container user")

	// ErrConsoleNotReceived is returned when a TTY process's console socket
	// does not deliver the pseudo-terminal master.
	ErrConsoleNotReceived = errors.New("console not received")

	// ErrExecNotKillable is returned when an exec cannot be given its own
	// cgroup v2 sub-cgroup with cgroup.kill (Linux 5.14 or later), so its
	// descendants could not be killed once its leader exits.
	ErrExecNotKillable = errors.New("exec refused: no killable per-exec cgroup")

	// ErrSeccompUnsupported is returned when a container's configuration
	// carries a seccomp profile and this build has no seccomp support (runc's
	// seccomp build tag and libseccomp), so the container is refused rather
	// than run unconfined.
	ErrSeccompUnsupported = errors.New("seccomp profile requested but this build has no seccomp support")
)

// OCIRuntimeNotFoundError provides details about a missing OCI runtime.
type OCIRuntimeNotFoundError struct {
	Runtime string
}

// Error returns the error message.
func (e *OCIRuntimeNotFoundError) Error() string {
	return "OCI runtime " + e.Runtime + " not found in PATH"
}

// Unwrap returns the sentinel error for type matching.
func (e *OCIRuntimeNotFoundError) Unwrap() error {
	return ErrOCIRuntimeNotFound
}

// ContainerError wraps an error with container context.
// The reasons a running unit left by an earlier process of the agent is
// not adopted. Each is matched with errors.Is on a UnitAdoptError.
var (
	// ErrUnitGone is returned when the unit's init has exited, or its
	// container is no longer known to the engine.
	ErrUnitGone = errors.New("unit is gone")

	// ErrUnitPidReused is returned when the unit's recorded init pid now
	// names another process: its start time differs from the recorded one.
	ErrUnitPidReused = errors.New("unit init pid was reused")

	// ErrUnitStateUnreadable is returned when the unit's state file, its
	// container record, its configuration or the engine's state is missing,
	// corrupt or disagrees with the others.
	ErrUnitStateUnreadable = errors.New("unit state unreadable")
)

// UnitAdoptError reports why a container left by an earlier process of the
// agent was not adopted. Reason is ErrUnitGone, ErrUnitPidReused or
// ErrUnitStateUnreadable; Err is the cause. The container was not adopted
// and is left for its clean-up.
type UnitAdoptError struct {
	ContainerID string
	Reason      error
	Err         error
}

// Error returns the error message.
func (e *UnitAdoptError) Error() string {
	msg := "adopt unit " + e.ContainerID + ": " + e.Reason.Error()
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

// Unwrap returns the reason and the cause, so errors.Is matches either.
func (e *UnitAdoptError) Unwrap() []error {
	return []error{e.Reason, e.Err}
}

// newUnitAdoptError returns a UnitAdoptError for the container. An err that
// is already a UnitAdoptError keeps its own reason.
func newUnitAdoptError(id string, reason, err error) error {
	var adoptErr *UnitAdoptError
	if errors.As(err, &adoptErr) {
		return err
	}
	return &UnitAdoptError{ContainerID: id, Reason: reason, Err: err}
}

type ContainerError struct {
	ContainerID string
	Operation   string
	Err         error
}

// Error returns the error message.
func (e *ContainerError) Error() string {
	var errMsg string
	if e.Err != nil {
		errMsg = e.Err.Error()
	}
	if e.ContainerID != "" {
		if errMsg != "" {
			return "container " + e.ContainerID + ": " + e.Operation + ": " + errMsg
		}
		return "container " + e.ContainerID + ": " + e.Operation
	}
	if errMsg != "" {
		return e.Operation + ": " + errMsg
	}
	return e.Operation
}

// Unwrap returns the underlying error.
func (e *ContainerError) Unwrap() error {
	return e.Err
}

// NewContainerError creates a new ContainerError.
func NewContainerError(containerID, operation string, err error) *ContainerError {
	return &ContainerError{
		ContainerID: containerID,
		Operation:   operation,
		Err:         err,
	}
}

// ImageError wraps an error with image context.
type ImageError struct {
	ImageRef  string
	Operation string
	Err       error
}

// Error returns the error message.
func (e *ImageError) Error() string {
	var errMsg string
	if e.Err != nil {
		errMsg = e.Err.Error()
	}
	if e.ImageRef != "" {
		if errMsg != "" {
			return "image " + e.ImageRef + ": " + e.Operation + ": " + errMsg
		}
		return "image " + e.ImageRef + ": " + e.Operation
	}
	if errMsg != "" {
		return e.Operation + ": " + errMsg
	}
	return e.Operation
}

// Unwrap returns the underlying error.
func (e *ImageError) Unwrap() error {
	return e.Err
}

// NewImageError creates a new ImageError.
func NewImageError(imageRef, operation string, err error) *ImageError {
	return &ImageError{
		ImageRef:  imageRef,
		Operation: operation,
		Err:       err,
	}
}

// ConfigValidationError wraps validation errors with field context.
type ConfigValidationError struct {
	Field   string
	Message string
}

// Error returns the error message.
func (e *ConfigValidationError) Error() string {
	return "invalid configuration: " + e.Field + ": " + e.Message
}

// NewConfigValidationError creates a new ConfigValidationError.
func NewConfigValidationError(field, message string) *ConfigValidationError {
	return &ConfigValidationError{
		Field:   field,
		Message: message,
	}
}

// WrappedError wraps an underlying cause with a contextual message while
// preserving errors.Is / errors.As matching through Unwrap. It replaces
// inline formatted-error constructions that wrap another error.
type WrappedError struct {
	Msg string
	Err error
}

// Error implements the error interface.
func (e *WrappedError) Error() string {
	return e.Msg + ": " + e.Err.Error()
}

// Unwrap returns the wrapped cause.
func (e *WrappedError) Unwrap() error {
	return e.Err
}
