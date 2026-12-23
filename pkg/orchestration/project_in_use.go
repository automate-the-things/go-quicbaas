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

import "time"

// The engine's half of the project delete fence (go-quicbaas#1303,
// engine-profiles R2). The project service checks, under a delete fence,
// that no engine profile still uses a project before it deletes it; the
// profile's store places the fence. Both sides speak the neutral vocabulary
// below, so the project service never imports a profile's package.
//
// A fence that finds the project already deleted (a tombstone) reports an
// error matching ErrProjectNotFound.

// ProjectDeleteFenceTTL is how long a project delete fence holds after it was
// last placed or renewed. A live delete renews its fence well inside this; a
// fence a crashed delete left behind stops holding after it.
const ProjectDeleteFenceTTL = 10 * time.Minute

// ProjectDeleteInProgressError refuses a project delete, or an update, while
// another delete of the same project holds a live fence. The caller retries
// once the other delete settles, and then finds the project gone or deletes
// it.
type ProjectDeleteInProgressError struct {
	TenantID  string
	ProjectID string
}

// Error implements the error interface.
func (e *ProjectDeleteInProgressError) Error() string {
	return "project " + e.ProjectID + " is already being deleted; retry once that delete settles"
}
