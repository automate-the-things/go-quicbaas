// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package distribution

import "strconv"

// MessageError is a typed error carrying a fully formatted message with no
// underlying cause. It replaces inline formatted-error constructions that do not wrap
// another error.
type MessageError struct {
	Msg string
}

// Error implements the error interface.
func (e *MessageError) Error() string {
	return e.Msg
}

// RangeMismatchError is returned when a chunk's Content-Range does not
// start where the upload's buffer ends, or does not match the chunk's
// length. Current is the number of bytes the upload holds.
type RangeMismatchError struct {
	Current int
}

// Error implements the error interface.
func (e *RangeMismatchError) Error() string {
	return "Content-Range does not continue the upload, which holds " + strconv.Itoa(e.Current) + " bytes"
}
