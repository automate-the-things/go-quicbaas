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

package credstore

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestCredstore_ParseReferenceName proves only a name ReferenceName could have
// produced for a minted ID parses; a static credential named "dynamic-..."
// does not.
func TestCredstore_ParseReferenceName(t *testing.T) {
	id := strings.Repeat("0123456789abcdef", 2*idBytes/16)
	require.Len(t, id, 2*idBytes)

	got, ok := ParseReferenceName(ReferenceName(id))
	require.True(t, ok)
	require.Equal(t, id, got)

	for _, name := range []string{
		id,                                  // no prefix
		"dynamic-config",                    // wrong length
		ReferenceName(id[:len(id)-1]),       // one short
		ReferenceName(id + "0"),             // one long
		ReferenceName(strings.ToUpper(id)),  // upper-case hex
		ReferenceName("g" + id[1:]),         // not hex
		ReferenceName(id[:len(id)-1] + "/"), // below '0'
		"",
	} {
		_, ok := ParseReferenceName(name)
		require.False(t, ok, "name %q must not parse", name)
	}
}

// TestCredstore_GenerateUsesTheReservedID proves a reserved credential ID is
// the one the credential is minted and stored under.
func TestCredstore_GenerateUsesTheReservedID(t *testing.T) {
	f := newFakeStores()
	g := newTestGenerator(t, f)
	id := strings.Repeat("ab", idBytes)
	ctx := credentials.WithReservedCredentialID(context.Background(), id)

	cred, err := g.Generate(ctx, testRole(nil))
	require.NoError(t, err)
	require.Equal(t, id, cred.CredentialID)
	_, ok := f.get("", ReferenceName(id))
	require.True(t, ok, "the credential must be stored under the reserved ID")
}

// TestCredstore_GenerateRefusesNilRole proves a nil role is an error and
// stores nothing.
func TestCredstore_GenerateRefusesNilRole(t *testing.T) {
	f := newFakeStores()
	g := newTestGenerator(t, f)
	_, err := g.Generate(context.Background(), nil)
	require.ErrorContains(t, err, "nil role")
	require.Equal(t, 0, f.count())
}

// TestCredstore_RevokeFailsClosedOnStoreFor proves a revoke for a tenant whose
// store cannot be resolved is an error, never a silent success.
func TestCredstore_RevokeFailsClosedOnStoreFor(t *testing.T) {
	f := newFakeStores()
	g := newTestGenerator(t, f)
	f.failFor = errors.New("tenant has no unsealed barrier")
	err := g.Revoke(tenantctx.WithTenant(context.Background(), "tenant-x"),
		&credentials.Credential{CredentialID: strings.Repeat("cd", idBytes)})
	require.ErrorContains(t, err, "credential store")
	require.ErrorIs(t, err, f.failFor)
}

// TestCredstore_RotateGenerateFailure proves a rotate whose generate fails
// returns no credential and leaves the old one in place.
func TestCredstore_RotateGenerateFailure(t *testing.T) {
	ctx := context.Background()
	f := newFakeStores()
	g := newTestGenerator(t, f)
	old, err := g.Generate(ctx, testRole(nil))
	require.NoError(t, err)

	next, err := g.Rotate(ctx, old, testRole(map[string]string{"length": "1"}))
	require.Error(t, err)
	require.Nil(t, next)
	_, ok := f.get("", ReferenceName(old.CredentialID))
	require.True(t, ok, "a failed rotate must not revoke the old credential")
}
