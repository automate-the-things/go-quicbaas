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

package container

import (
	"context"
)

// MeasurementLogStore persists a node's measurement log so that a restarted
// node agent keeps the launches it measured before the restart. go-quicbaas
// keeps it in the Verifier's go-qrdb store (service.NewMeasurementLogStore).
type MeasurementLogStore interface {
	// LoadMeasurementLog returns the stored log, or nil when none is stored.
	LoadMeasurementLog(ctx context.Context) ([]MeasurementLogEntry, error)

	// SaveMeasurementLog replaces the stored log with entries.
	SaveMeasurementLog(ctx context.Context, entries []MeasurementLogEntry) error

	// LoadLaunchBindings returns the stored launch bindings (the ID of each
	// running measured container to "<hex Chain of its launch's log
	// entry>@<launching tenant>"), or nil when none are stored. A binding
	// stored by an older version carries no tenant; it is dropped and the
	// container's attestation is refused.
	LoadLaunchBindings(ctx context.Context) (map[string]string, error)

	// SaveLaunchBindings replaces the stored launch bindings.
	SaveLaunchBindings(ctx context.Context, bindings map[string]string) error
}
