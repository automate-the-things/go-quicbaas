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

package statebackend

import (
	"errors"
	"fmt"
)

var (
	// ErrInvalidName is returned when a state name is empty, too long or
	// carries characters outside [A-Za-z0-9._-].
	ErrInvalidName = errors.New("statebackend: invalid state name")

	// ErrNoTenant is returned when the request carries no authenticated
	// tenant.
	ErrNoTenant = errors.New("statebackend: no authenticated tenant")

	// ErrInvalidLockInfo is returned when a LOCK body is not lock info
	// with an ID.
	ErrInvalidLockInfo = errors.New("statebackend: invalid lock info")

	// ErrLockNotHeld is returned when a lock is released, or a write names
	// a lock id, while no lock is held on the state.
	ErrLockNotHeld = errors.New("statebackend: lock not held")

	// ErrStateTooLarge is returned when a POST body exceeds the handler's
	// state size limit.
	ErrStateTooLarge = errors.New("statebackend: state too large")
)

// LockedError reports that another lock holds the state. Holder is the
// holder's lock info, or nil when the record vanished between the attempt
// and the read.
type LockedError struct {
	Holder *LockInfo
}

// Error implements error.
func (e *LockedError) Error() string {
	if e.Holder == nil {
		return "statebackend: state is locked"
	}
	return fmt.Sprintf("statebackend: state is locked by lock %q", e.Holder.ID)
}
