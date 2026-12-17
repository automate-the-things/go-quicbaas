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
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmsca "github.com/jeremyhahn/go-xkms/pkg/ca"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// caStartStoreCA wraps the CA the server builds so a test can choose what
// Load reports and count how often Init runs.
type caStartStoreCA struct {
	xkmssdk.TrustedCA

	loadErr   error // when non-nil, Load returns it instead of the real result
	initCalls atomic.Int32
}

func (c *caStartStoreCA) Load(ctx context.Context) error {
	if c.loadErr != nil {
		return c.loadErr
	}
	return c.TrustedCA.Load(ctx)
}

func (c *caStartStoreCA) Init(ctx context.Context) error {
	c.initCalls.Add(1)
	return c.TrustedCA.Init(ctx)
}

// startCAWithLoadErr runs initializeCA on a fresh server whose CA Load
// returns loadErr (nil keeps the real Load) and returns the start-up error
// together with the wrapping CA.
func startCAWithLoadErr(t *testing.T, loadErr error) (error, *caStartStoreCA) {
	t.Helper()
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	var wrapped *caStartStoreCA
	seamMu.Lock()
	origFn := newCAFn
	newCAFn = func(p *xkmssdk.TrustedCAParams) (xkmssdk.TrustedCA, error) {
		inner, err := origFn(p)
		if err != nil {
			return nil, err
		}
		wrapped = &caStartStoreCA{TrustedCA: inner, loadErr: loadErr}
		return wrapped, nil
	}
	seamMu.Unlock()
	t.Cleanup(func() {
		seamMu.Lock()
		newCAFn = origFn
		seamMu.Unlock()
	})

	startErr := srv.initializeCA()
	require.NotNil(t, wrapped, "the CA constructor seam must be reached")
	return startErr, wrapped
}

// TestCAStart_RefusesStoreItCannotLoad: when Load reports anything other
// than an empty store, start-up refuses with ErrCAStoreUnloadable and never
// creates a new CA.
func TestCAStart_RefusesStoreItCannotLoad(t *testing.T) {
	cases := map[string]error{
		"read_failure": fmt.Errorf("failed to load root certificate: %w",
			errors.New("certificate store read failed")),
		"key_missing": fmt.Errorf("root key not found: %w", xkmsca.ErrKeyStoreRequired),
	}
	for name, loadErr := range cases {
		t.Run(name, func(t *testing.T) {
			startErr, ca := startCAWithLoadErr(t, loadErr)
			require.Error(t, startErr, "start-up must refuse a CA store it cannot load")
			assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
			assert.ErrorIs(t, startErr, loadErr, "the load failure is kept as the cause")
			assert.Equal(t, int32(0), ca.initCalls.Load(), "no new CA may be created")
		})
	}
}

// TestCAStart_InitialisesEmptyStore: an empty store (Load reports
// ErrCertificateNotFound) gets a new CA, created exactly once.
func TestCAStart_InitialisesEmptyStore(t *testing.T) {
	t.Run("real_empty_store", func(t *testing.T) {
		startErr, ca := startCAWithLoadErr(t, nil)
		require.NoError(t, startErr)
		assert.Equal(t, int32(1), ca.initCalls.Load())
	})
	t.Run("wrapped_not_found", func(t *testing.T) {
		notFound := fmt.Errorf("root certificate: %w", xkmsca.ErrCertificateNotFound)
		startErr, ca := startCAWithLoadErr(t, notFound)
		require.NoError(t, startErr)
		assert.Equal(t, int32(1), ca.initCalls.Load())
	})
}
