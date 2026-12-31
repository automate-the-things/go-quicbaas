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

package config

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-objstore/pkg/factory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
)

// assertArchiveBackendBuilt checks that the build tag linked the archiver
// into go-objstore's factory.
func assertArchiveBackendBuilt(t *testing.T, name string) {
	t.Helper()
	require.True(t, factory.IsArchiverRegistered(name), "%s tag is on but its archiver is not registered", name)
}

// assertArchiveBackendNotBuilt checks that, without its build tag, the
// archiver is not linked into go-objstore's factory.
func assertArchiveBackendNotBuilt(t *testing.T, name string) {
	t.Helper()
	require.False(t, factory.IsArchiverRegistered(name), "%s tag is off but its archiver is registered", name)
}

// The Glacier and Azure Archive types are not storage backends in this row:
// CreateStorageBackendByType refuses them as unsupported whatever the tags.
func TestCreateStorageBackendByType_ArchiveTypesUnsupported(t *testing.T) {
	for _, name := range []string{"glacier", "azurearchive"} {
		t.Run(name, func(t *testing.T) {
			s, err := CreateStorageBackendByType(name, map[string]string{})
			require.Error(t, err)
			assert.Nil(t, s)
			var ub *api.UnsupportedBackendError
			require.True(t, errors.As(err, &ub), "got %T, want an UnsupportedBackendError: %v", err, err)
			assert.Equal(t, name, ub.Backend)
			assert.Contains(t, err.Error(), name)
		})
	}
}
