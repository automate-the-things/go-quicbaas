package unit

import (
	"errors"

	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// The reasons a seccomp profile is refused. Each reaches the caller as the
// cause of a UnitLaunchError.
var (
	// ErrSeccompUnsupported: this build cannot install a filter (it was built
	// without cgo, the seccomp build tag and libseccomp).
	ErrSeccompUnsupported = errors.New("this build cannot install a seccomp filter")
	// ErrSeccompEmpty: the profile names no action and no system call, so it
	// would filter nothing.
	ErrSeccompEmpty = errors.New("the seccomp profile is empty")
	// ErrSeccompNotify: the profile hands system calls to a listener, which
	// the supervisor does not have.
	ErrSeccompNotify = errors.New("the seccomp profile needs a listener")
)

// checkSeccomp refuses a profile this build cannot install, one that filters
// nothing, and one that needs a listener.
func checkSeccomp(profile *specs.LinuxSeccomp) error {
	if !seccompSupported {
		return ErrSeccompUnsupported
	}
	if profile.DefaultAction == "" && len(profile.Syscalls) == 0 {
		return ErrSeccompEmpty
	}
	if profile.ListenerPath != "" || profile.DefaultAction == specs.ActNotify {
		return ErrSeccompNotify
	}
	for _, call := range profile.Syscalls {
		if call.Action == specs.ActNotify {
			return ErrSeccompNotify
		}
	}
	return convertSeccomp(profile)
}

// installSeccomp puts the filter of profile on this process. Every later
// system call of it, and of the program it executes, passes the filter.
func installSeccomp(profile *specs.LinuxSeccomp) error {
	if err := checkSeccomp(profile); err != nil {
		return err
	}
	return loadSeccomp(profile)
}
