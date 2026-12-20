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

package seedguard_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/internal/seedguard"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

func trustPEM(t *testing.T) (string, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), der
}

func ptr(s string) *string { return &s }

// TestCheckStartup proves the shared start-up guard: no block starts, a
// pinned key alone starts, and any configured seed is refused with the
// block's typed error or seedguard.ErrSeedNotApplied.
func TestCheckStartup(t *testing.T) {
	keyPEM, der := trustPEM(t)
	seed := ptr("/etc/quicbaas/seed.json")

	require.NoError(t, seedguard.CheckStartup(nil, nil))
	require.NoError(t, seedguard.CheckStartup(nil, &keyPEM))
	require.ErrorIs(t, seedguard.CheckStartup(seed, &keyPEM), seedguard.ErrSeedNotApplied)
	require.NoError(t, seedguard.Validate(seed, &keyPEM), "the block itself is well formed")
	require.ErrorIs(t, seedguard.CheckStartup(seed, nil), seedguard.ErrSeedWithoutTrust)
	require.ErrorIs(t, seedguard.CheckStartup(seed, ptr("not a key")), seedguard.ErrSeedTrustNotPublicKey)
	require.ErrorIs(t, seedguard.CheckStartup(ptr(" "), &keyPEM), seedguard.ErrSeedBlank)

	got, err := seedguard.TrustKey(keyPEM)
	require.NoError(t, err)
	require.Equal(t, der, got)
}

// TestBootstrapConfig_PublishesNoGuardMethod proves the temporary refusal
// policy is not published on the config type (#3739): the guard lives only
// in this internal package.
func TestBootstrapConfig_PublishesNoGuardMethod(t *testing.T) {
	typ := reflect.TypeOf(config.BootstrapConfig{})
	require.Zero(t, typ.NumMethod(), "BootstrapConfig exports no methods")
	require.Zero(t, reflect.PointerTo(typ).NumMethod(), "*BootstrapConfig exports no methods")
}
