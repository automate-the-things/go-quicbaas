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
// system service, and refuses when that service cannot read them.
func TestSystemStoreAdapter_Versions(t *testing.T) {
	ctx := context.Background()

	plain := systemStoreAdapter{svc: dscPlainSystemStore{}}
	_, err := plain.ListVersions(ctx, "n")
	require.ErrorIs(t, err, errNoSystemCredentialVersions)
	_, err = plain.RetrieveVersion(ctx, "n", 1)
	require.ErrorIs(t, err, errNoSystemCredentialVersions)

	sys := &dscVersionedSystemStore{}
	versioned := systemStoreAdapter{svc: sys}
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
