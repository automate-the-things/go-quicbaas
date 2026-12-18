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
	// errInvalidName is returned when a state name is empty, too long or
	// carries characters outside [A-Za-z0-9._-].
	errInvalidName = errors.New("statebackend: invalid state name")

	// errNoTenant is returned when the request carries no authenticated
	// tenant.
	errNoTenant = errors.New("statebackend: no authenticated tenant")

	// errInvalidLockInfo is returned when a LOCK body is not lock info
	// with an ID.
	errInvalidLockInfo = errors.New("statebackend: invalid lock info")

	// errLockNotHeld is returned when a lock is released, or a write names
	// a lock id, while no lock is held on the state.
	errLockNotHeld = errors.New("statebackend: lock not held")

	// errStateTooLarge is returned when a POST body exceeds the handler's
	// state size limit.
	errStateTooLarge = errors.New("statebackend: state too large")

	// errGuardBusy is returned when another request held the state's write
	// guard for the whole wait.
	errGuardBusy = errors.New("statebackend: state is busy")

	// errGuardLost is returned when a request's write guard expired or was
	// taken by another request before its commit, which is then not made.
	errGuardLost = errors.New("statebackend: write guard lost")
)

// lockedError reports that another lock holds the state. Holder is the
// holder's lock info, or nil when the record vanished between the attempt
// and the read.
type lockedError struct {
	Holder *LockInfo
}

// Error implements error.
func (e *lockedError) Error() string {
	if e.Holder == nil {
		return "statebackend: state is locked"
	}
	return fmt.Sprintf("statebackend: state is locked by lock %q", e.Holder.ID)
}
