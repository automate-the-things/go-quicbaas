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
)

// ErrGoBuildCache indicates the shared Go build cache could not be
// configured or prepared for a sandbox container.
var ErrGoBuildCache = errors.New("container: go build cache")

// GoBuildCacheError reports a shared Go build cache that is misconfigured or
// could not be prepared for a spawn.
type GoBuildCacheError struct {
	// Root is the configured cache root.
	Root string

	// Reason says what is wrong with it.
	Reason string

	// Cause is the underlying failure, when there is one.
	Cause error
}

// Error implements the error interface.
func (e *GoBuildCacheError) Error() string {
	msg := ErrGoBuildCache.Error() + ": " + e.Root + ": " + e.Reason
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns both the sentinel and cause for errors.Is/As support.
func (e *GoBuildCacheError) Unwrap() []error {
	if e.Cause != nil {
		return []error{ErrGoBuildCache, e.Cause}
	}
	return []error{ErrGoBuildCache}
}
