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

package fleet

import "errors"

// This file declares the shared typed errors used across the agent package so
// that no fmt.Errorf strings escape the package. Callers distinguish failure
// modes with errors.Is (sentinel match) or errors.As (typed match).

// SentinelDetailError wraps a package sentinel error with a contextual detail
// string (e.g. the offending config field or backend name) while preserving
// errors.Is(err, Sentinel). It is the typed replacement for
// fmt.Errorf("%w: detail", sentinel).
type SentinelDetailError struct {
	// Sentinel is the wrapped package sentinel (e.g. ErrConfigFieldRequired).
	Sentinel error
	// Detail is the human-readable context appended after the sentinel text.
	Detail string
}

// Error implements the error interface.
func (e *SentinelDetailError) Error() string {
	if e.Detail == "" {
		return e.Sentinel.Error()
	}
	return e.Sentinel.Error() + ": " + e.Detail
}

// Unwrap returns the wrapped sentinel for errors.Is support.
func (e *SentinelDetailError) Unwrap() error {
	return e.Sentinel
}

// OpError wraps an underlying error with the failing operation's context. It is
// the typed replacement for fmt.Errorf("op: %w", err) and preserves
// errors.Is/As traversal against the wrapped cause.
type OpError struct {
	// Op names the failing operation, e.g. "agent: create work dir".
	Op string
	// Cause is the wrapped underlying error.
	Cause error
}

// Error implements the error interface.
func (e *OpError) Error() string {
	return e.Op + ": " + e.Cause.Error()
}

// Unwrap returns the wrapped cause for errors.Is/As support.
func (e *OpError) Unwrap() error {
	return e.Cause
}

// The settings of the static set, as a configuration file names them.
const (
	staticUnitsPathSetting  = "static_units.path"
	staticUnitsIDSetting    = "static_units.id"
	staticUnitsTrustSetting = "static_units.trust"
)

var (
	// ErrStaticUnitsPathNotAbsolute reports a static_units.path that is not an
	// absolute path.
	ErrStaticUnitsPathNotAbsolute = errors.New("must be an absolute path")

	// ErrStaticUnitsNotServed reports a configured static set. This build
	// checks the settings and starts no static unit yet, so the daemon refuses
	// to start rather than run without units the operator named.
	ErrStaticUnitsNotServed = errors.New("is set, but this build does not start static units yet")
)

// StaticUnitsConfigError reports a static_units setting that is refused. It
// names the setting and never repeats its value.
type StaticUnitsConfigError struct {
	// Setting is the refused setting, e.g. "static_units.id".
	Setting string
	// Cause is ErrConfigFieldRequired, one of the ErrStaticUnits errors, or
	// the reason the pinned keys were refused.
	Cause error
}

// Error implements the error interface.
func (e *StaticUnitsConfigError) Error() string {
	return "agent: " + e.Setting + ": " + e.Cause.Error()
}

// Unwrap returns the cause for errors.Is/As support.
func (e *StaticUnitsConfigError) Unwrap() error {
	return e.Cause
}

// RefuseStaticUnits returns a *StaticUnitsConfigError wrapping
// ErrStaticUnitsNotServed when cfg names a static set, and nil when it names
// none.
func RefuseStaticUnits(cfg *Config) error {
	if !cfg.StaticUnits.Configured() {
		return nil
	}
	return &StaticUnitsConfigError{Setting: staticUnitsPathSetting, Cause: ErrStaticUnitsNotServed}
}
