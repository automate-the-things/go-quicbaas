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

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProductionChecklistStatesTheMemlockFloor pins the production
// checklist's RLIMIT_MEMLOCK floor to the daemon's own numbers: the headroom
// it keeps below the ceiling, the minimum budget it accepts, and their sum,
// the smallest bounded ceiling the daemon starts under.
func TestProductionChecklistStatesTheMemlockFloor(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "deployment", "production-checklist.md")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	doc := string(raw)

	assert.Contains(t, doc, "RLIMIT_MEMLOCK")
	assert.Contains(t, doc, fmt.Sprintf("%d MiB of headroom", secureMemoryHeadroomBytes>>20))
	assert.Contains(t, doc, fmt.Sprintf("under %d MiB", minSecureMemoryBudgetBytes>>20))
	assert.Contains(t, doc, fmt.Sprintf("%d MiB", (secureMemoryHeadroomBytes+minSecureMemoryBudgetBytes)>>20))
}
