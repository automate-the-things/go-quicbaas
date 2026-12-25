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

package health

import (
	"errors"
	"strconv"
)

// ErrConfig marks a monitor or a handler that lacks something it needs, and a
// monitor that is started when it cannot be.
var ErrConfig = errors.New("health: incomplete configuration")

// HTTPStatusError is an answer to an httpGet probe whose status is outside
// 200 to 399.
type HTTPStatusError struct {
	// Code is the answer's status.
	Code int
}

// Error gives the status only, never the answer's body.
func (e *HTTPStatusError) Error() string {
	return "answered status " + strconv.Itoa(e.Code)
}

// ExitCodeError is a command of an exec probe that exited with a code other
// than 0.
type ExitCodeError struct {
	// Code is the command's exit code.
	Code int
}

// Error gives the exit code only, never the command's output.
func (e *ExitCodeError) Error() string {
	return "command exited with code " + strconv.Itoa(e.Code)
}
