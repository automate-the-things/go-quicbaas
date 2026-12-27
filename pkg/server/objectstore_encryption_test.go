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

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

func TestEnsureObjectStoreKey(t *testing.T) {
	errMiss := &qberrors.QBError{Code: qberrors.ErrNotFound, Op: "test", Err: kms.ErrKeyNotFound}
	errGet := errors.New("test: kms unreachable")
	errGen := errors.New("test: generate failed")
	tests := []struct {
		name string
		kms  *fakePolicyKMS
		want error
		gens []string
	}{
		{"existing key is kept", &fakePolicyKMS{}, nil, nil},
		{"missing key is created", &fakePolicyKMS{getErrs: []error{errMiss}}, nil, []string{"k"}},
		{"another lookup failure creates nothing", &fakePolicyKMS{getErrs: []error{errGet}}, errGet, nil},
		{"failed creation is returned", &fakePolicyKMS{getErrs: []error{errMiss}, genErr: errGen}, errGen, []string{"k"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ErrorIs(t, ensureObjectStoreKey(context.Background(), tt.kms, "k"), tt.want)
			assert.Equal(t, tt.gens, tt.kms.gens)
		})
	}
}

// A backend that must encrypt refuses the start when it cannot, where one
// without encryption is left out with a warning.
func TestStartCatalogManager_EncryptedBackend(t *testing.T) {
	useMemoryCatalogKV(t)

	t.Run("no KMS refuses the start", func(t *testing.T) {
		srv := newPrimaryBackendTestServer(t, "hot", "hot")
		srv.config.ObjectStorage.Backends["hot"].SetEncryptionKey("k")
		require.ErrorIs(t, srv.startCatalogManager(), errObjectStoreKMSUnavailable)
		assert.Nil(t, srv.backendManager)
		require.NoError(t, srv.stopCatalogManager())
	})

	for _, tt := range []struct {
		name    string
		backend string
		key     string
		refused bool
	}{
		{"encrypted backend opens", "memory", "k", false},
		{"encrypted backend that cannot open refuses the start", "no-such-type", "k", true},
		{"plain backend that cannot open is left out", "no-such-type", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := newPrimaryBackendTestServer(t, "hot", "hot")
			srv.config.KMS.Enabled = true
			require.NoError(t, srv.startKMS())
			t.Cleanup(func() { assert.NoError(t, srv.kmsManager.Close()) })
			srv.config.ObjectStorage.Backends["hot"].Type = tt.backend
			srv.config.ObjectStorage.Backends["hot"].SetEncryptionKey(tt.key)

			err := srv.startCatalogManager()
			if tt.refused {
				require.Error(t, err)
				assert.Nil(t, srv.backendManager)
				require.NoError(t, srv.stopCatalogManager())
				return
			}
			require.NoError(t, err)
			stopCatalogComponents(t, srv)
			if tt.key != "" {
				_, err := srv.kmsManager.GetKey(context.Background(), tt.key)
				assert.NoError(t, err, "the key was created")
			}
		})
	}
}
