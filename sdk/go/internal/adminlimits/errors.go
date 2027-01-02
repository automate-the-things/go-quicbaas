// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package adminlimits

import (
	"strings"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// FieldNotStoredError is the refusal of an admin assignment request that sets a
// limit no server stores or enforces. Fields names the set ones.
type FieldNotStoredError struct {
	Fields []string
}

// Error implements the error interface.
func (e *FieldNotStoredError) Error() string {
	return "admin assignment does not store field(s): " + strings.Join(e.Fields, ", ")
}

// Unwrap returns ErrFieldNotStored so callers can match it with errors.Is.
func (e *FieldNotStoredError) Unwrap() error {
	return ErrFieldNotStored
}

// ErrFieldNotStored is what every FieldNotStoredError unwraps to. It is an
// invalid-input error with its own identity: a coded SDK error matches every
// other one with its code, so one used as the sentinel would match any invalid
// input.
var ErrFieldNotStored error = &fieldNotStoredSentinel{
	coded: errors.NewInvalidInput("iam.admin", "admin assignment request carries a field the assignment does not store"),
}

// fieldNotStoredSentinel is the type of ErrFieldNotStored.
type fieldNotStoredSentinel struct {
	coded error
}

// Error implements the error interface.
func (e *fieldNotStoredSentinel) Error() string {
	return e.coded.Error()
}

// Unwrap returns the coded error, which carries the invalid-input code.
func (e *fieldNotStoredSentinel) Unwrap() error {
	return e.coded
}
