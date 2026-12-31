//go:build cgo

package unit

import (
	"github.com/opencontainers/runc/libcontainer/seccomp"
	"github.com/opencontainers/runc/libcontainer/specconv"
	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// seccompSupported reports whether this build can install a filter: runc's
// support needs cgo, the seccomp build tag and libseccomp.
var seccompSupported = seccomp.Enabled

// convertSeccomp reports whether the filter of profile can be built.
func convertSeccomp(profile *specs.LinuxSeccomp) error {
	_, err := specconv.SetupSeccomp(profile)
	return err
}

// loadSeccomp puts the filter of profile on this process.
func loadSeccomp(profile *specs.LinuxSeccomp) error {
	config, err := specconv.SetupSeccomp(profile)
	if err != nil {
		return err
	}
	_, err = seccomp.InitSeccomp(config)
	return err
}
