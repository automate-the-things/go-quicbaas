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

//go:build !awss3

package objectstore

import (
	"errors"
	"testing"

	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Without the awss3 tag the engine has no s3 provider: New returns the
// engine's unsupported-provider error unwrapped.
func TestNew_UntaggedProviderUnsupported(t *testing.T) {
	s, err := New("s3", map[string]string{"bucket": "b", "region": "us-east-1"})
	require.Error(t, err)
	assert.Nil(t, s)
	var unsupported *qrdbstorage.ObjStoreUnsupportedProviderError
	assert.True(t, errors.As(err, &unsupported), "want *ObjStoreUnsupportedProviderError, got %T: %v", err, err)
}
