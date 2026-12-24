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

//go:build !integration

package server

import (
	"context"
	"errors"
	"testing"

	qrdbsecure "github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// dscPlainSystemStore is a system credential service that cannot read
// retained versions.
type dscPlainSystemStore struct{}

func (dscPlainSystemStore) CredentialStore(context.Context, string, []byte) error { return nil }
func (dscPlainSystemStore) CredentialDelete(context.Context, string) error        { return nil }
func (dscPlainSystemStore) CredentialRetrieveBuffer(context.Context, string) (*qrdbsecure.Buffer, error) {
	return nil, qrdbsdk.ErrCredentialNotFound
}

// dscVersionedSystemStore reads retained versions, and records what it was
// asked for.
type dscVersionedSystemStore struct {
	dscPlainSystemStore
	name    string
	version uint64
	err     error
}

func (s *dscVersionedSystemStore) CredentialListVersions(_ context.Context, name string) ([]qrdbsdk.CredentialVersion, error) {
	s.name = name
	if s.err != nil {
		return nil, s.err
	}
	return []qrdbsdk.CredentialVersion{{Version: 1}, {Version: 2}}, nil
}

func (s *dscVersionedSystemStore) CredentialRetrieveVersionBuffer(_ context.Context, name string, version uint64) (*qrdbsecure.Buffer, error) {
	s.name, s.version = name, version
	if s.err != nil {
		return nil, s.err
	}
	return dscBuffer([]byte("v1"), nil)
}

// The system adapter reads a credential's retained versions through the
// system service. Over a service that cannot read them it is no version
// reader at all, so the generator's teardown check sees what it lacks.
func TestSystemStoreAdapter_Versions(t *testing.T) {
	ctx := context.Background()

	plain := systemStoreFor(dscPlainSystemStore{})
	_, isReader := plain.(credstore.VersionReader)
	require.False(t, isReader, "a system store that cannot read versions claims it can")
	_, isRetriever := plain.(credstore.Retriever)
	require.True(t, isRetriever)

	sys := &dscVersionedSystemStore{}
	versioned, ok := systemStoreFor(sys).(credstore.VersionReader)
	require.True(t, ok, "a system store that reads versions is no version reader")
	versions, err := versioned.ListVersions(ctx, "cred-a")
	require.NoError(t, err)
	require.Len(t, versions, 2)
	require.Equal(t, "cred-a", sys.name)

	value, err := versioned.RetrieveVersion(ctx, "cred-b", 1)
	require.NoError(t, err)
	require.Equal(t, []byte("v1"), value)
	require.Equal(t, "cred-b", sys.name)
	require.Equal(t, uint64(1), sys.version)

	sys.err = errors.New("versions unavailable")
	_, err = versioned.ListVersions(ctx, "cred-a")
	require.ErrorIs(t, err, sys.err)
	_, err = versioned.RetrieveVersion(ctx, "cred-a", 1)
	require.ErrorIs(t, err, sys.err)
}

// dscCountingPlainSystemStore is a system credential service that cannot read
// retained versions, and counts the values written to it.
type dscCountingPlainSystemStore struct {
	dscPlainSystemStore
	puts int
}

func (s *dscCountingPlainSystemStore) CredentialStore(context.Context, string, []byte) error {
	s.puts++
	return nil
}

// A system-scope mint into a system credential service that cannot read
// retained versions is refused before anything is written: the generator
// could not finish that credential's teardown.
func TestDynamicSecretCredentials_SystemStoreWithoutVersionsIsRefused(t *testing.T) {
	sys := &dscCountingPlainSystemStore{}
	gen, err := credstore.NewGenerator(dynamicCredentialStores(nil, sys, credentialTenantScope))
	require.NoError(t, err)

	_, err = gen.Generate(tenantctx.WithSystem(context.Background()), dscRole())
	require.ErrorIs(t, err, credstore.ErrStoreCannotTearDown)
	require.Zero(t, sys.puts, "a credential was minted into a store that cannot tear it down")

	versioned := &dscVersionedSystemStore{}
	gen, err = credstore.NewGenerator(dynamicCredentialStores(nil, versioned, credentialTenantScope))
	require.NoError(t, err)
	_, err = gen.Generate(tenantctx.WithSystem(context.Background()), dscRole())
	require.NoError(t, err, "a system store that reads versions was refused")
}
