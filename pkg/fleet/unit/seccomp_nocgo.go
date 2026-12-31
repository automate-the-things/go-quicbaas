//go:build !cgo

package unit

import specs "github.com/opencontainers/runtime-spec/specs-go"

// seccompSupported is false: installing a filter needs cgo.
var seccompSupported = false

func convertSeccomp(*specs.LinuxSeccomp) error { return ErrSeccompUnsupported }

func loadSeccomp(*specs.LinuxSeccomp) error { return ErrSeccompUnsupported }
