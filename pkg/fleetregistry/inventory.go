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

package fleetregistry

import (
	"errors"
	"fmt"
)

// ErrPlacementInventoryInvalid is the sentinel every
// PlacementInventoryInvalidError unwraps to.
var ErrPlacementInventoryInvalid = errors.New("placement: inventory record names no host")

// PlacementInventoryInvalidError refuses a registry record the inventory
// cannot trust: one that names no host, does not decode, or names another
// tenant. Dropping it would leave work the report can never place; it is
// named instead. Reason is empty for a record that names no host.
type PlacementInventoryInvalidError struct {
	TenantID string
	NodeID   string
	Reason   string
}

func (e *PlacementInventoryInvalidError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("placement inventory: fleet node %q in tenant %q names no host", e.NodeID, e.TenantID)
	}
	return fmt.Sprintf("placement inventory: fleet node %q in tenant %q %s", e.NodeID, e.TenantID, e.Reason)
}

func (e *PlacementInventoryInvalidError) Unwrap() error { return ErrPlacementInventoryInvalid }
