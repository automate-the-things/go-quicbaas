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

import "context"

// guardedTransactor is a store's multi-key conditional write: every guard key
// must hold exactly its value, and then every put applies, in ONE atomic step.
// When any guard fails nothing is written and committed is false.
//
// It is the lower layer's own primitive (go-qrdb's transaction), never one
// assembled here out of single-key writes: a rename commits its record and its
// name under a compare on its name hold, so a rename whose hold expired and was
// taken cannot land half of itself. A store without one refuses with
// kvstore.ErrNoTransaction (core's sentinel, which this package returns too).
type guardedTransactor interface {
	CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (committed bool, err error)
}
