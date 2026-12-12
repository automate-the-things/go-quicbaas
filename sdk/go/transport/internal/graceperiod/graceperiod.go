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

// Package graceperiod turns the typed SDK's absolute deletion time
// (DeletionRequest.ScheduledFor) into the whole-day grace period the server
// reads. The REST and gRPC transports send the same field, so they share
// this one conversion.
package graceperiod

import (
	"math"
	"time"
)

// DaysUntil returns the number of whole days from now until scheduled,
// rounded up, so the grace window the server opens never ends before the
// time the caller asked for. A time that is not after now yields 0, which
// the server reads as "use the default". The result is not capped: a time
// beyond the server's maximum yields a value the server refuses, rather
// than a shorter window the caller did not ask for.
func DaysUntil(scheduled, now time.Time) int {
	d := scheduled.Sub(now)
	if d <= 0 {
		return 0
	}
	return int(math.Ceil(d.Hours() / 24))
}

// Int32 narrows a day count to the int32 the gRPC request carries,
// saturating at the int32 bounds instead of wrapping, so an oversized count
// stays oversized and is refused by the server rather than arriving as a
// small value.
func Int32(days int) int32 {
	if days > math.MaxInt32 {
		return math.MaxInt32
	}
	if days < math.MinInt32 {
		return math.MinInt32
	}
	return int32(days)
}
