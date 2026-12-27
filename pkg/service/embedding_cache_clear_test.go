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

package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// requireCacheClearRefused asserts that a cache clear was refused as not
// supported and reported no removed entries.
func requireCacheClearRefused(t *testing.T, resp *ClearEmbeddingCacheResponse, err error) {
	t.Helper()
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, quicbaasErrors.ErrUnimplemented, quicbaasErrors.Code(err))
	assert.Contains(t, err.Error(), "not supported")
}
