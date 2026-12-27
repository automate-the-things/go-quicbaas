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

package volume

import (
	"errors"
	"fmt"
)

// The sentinels every *Error of this package matches under errors.Is.
var (
	// ErrNoTenant marks a call whose context carries no verified tenant.
	ErrNoTenant = errors.New("volume: no tenant in the caller's identity")
	// ErrInvalid marks a volume or an attachment that is not well formed.
	ErrInvalid = errors.New("volume: invalid request")
	// ErrAlgorithmRequired marks a volume that names no cipher or no
	// integrity mode.
	ErrAlgorithmRequired = errors.New("volume: an algorithm identifier is required")
	// ErrUnknownAlgorithm marks an identifier go-xkms does not know.
	ErrUnknownAlgorithm = errors.New("volume: unknown algorithm identifier")
	// ErrNotFound marks a volume the caller's tenant does not have. The
	// volume of another tenant gives the same answer.
	ErrNotFound = errors.New("volume: not found")
	// ErrExists marks a create of a name the tenant already uses.
	ErrExists = errors.New("volume: already exists")
	// ErrNotAttached marks a volume that has no attachment.
	ErrNotAttached = errors.New("volume: not attached")
	// ErrAttached marks an attach of a volume that already has an attachment.
	ErrAttached = errors.New("volume: already attached")
	// ErrStore marks a store read or write that failed.
	ErrStore = errors.New("volume: store unavailable")
	// ErrGuardedWriteUnsupported marks a tenant's store that cannot decide
	// between two writers. The write is refused, never done without the
	// condition.
	ErrGuardedWriteUnsupported = errors.New("volume: the store has no conditional write")
	// ErrNoResolver marks a Store built without a tenant store resolver.
	ErrNoResolver = errors.New("volume: a tenant store resolver is required")
)

// Error is a failed operation on a volume. It never names a tenant.
type Error struct {
	// Op is the operation that failed.
	Op string
	// Volume is the volume's name, empty when the operation names none.
	Volume string
	// Err is the cause; it wraps one of the package's sentinels, or
	// writerclass.ErrRefused.
	Err error
}

func (e *Error) Error() string {
	if e.Volume == "" {
		return e.Op + ": " + e.Err.Error()
	}
	return fmt.Sprintf("%s %q: %s", e.Op, e.Volume, e.Err)
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Err }

// storeFailed classifies err as a failure of the store and keeps its cause.
func storeFailed(op, volume string, err error) error {
	return &Error{Op: op, Volume: volume, Err: fmt.Errorf("%w: %w", ErrStore, err)}
}
