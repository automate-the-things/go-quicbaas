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
	"testing"
)

func TestPlacementInventoryInvalidError(t *testing.T) {
	for name, tc := range map[string]struct {
		reason string
		want   string
	}{
		"no host": {"", `placement inventory: fleet node "n1" in tenant "acme" names no host`},
		"reason":  {"does not decode", `placement inventory: fleet node "n1" in tenant "acme" does not decode`},
	} {
		t.Run(name, func(t *testing.T) {
			var err error = &PlacementInventoryInvalidError{TenantID: "acme", NodeID: "n1", Reason: tc.reason}
			if got := err.Error(); got != tc.want {
				t.Errorf("Error() = %q, want %q", got, tc.want)
			}
			if !errors.Is(err, ErrPlacementInventoryInvalid) {
				t.Errorf("errors.Is(%v, ErrPlacementInventoryInvalid) = false, want true", err)
			}
		})
	}
}
