//go:build mcp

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

package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

func TestGetAgentRef(t *testing.T) {
	ref := getAgentRef(map[string]interface{}{"lead": map[string]interface{}{"pool_id": "leads"}}, "lead")
	assert.Equal(t, orchestration.PoolRefTo("leads"), ref)
	assert.True(t, getAgentRef(map[string]interface{}{"lead": "x"}, "lead").IsZero())
	assert.True(t, getAgentRef(map[string]interface{}{}, "lead").IsZero())
}
