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
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-objstore/pkg/common"
	"github.com/jeremyhahn/go-objstore/pkg/factory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingArchiver is a fake common.Archiver that records each key and
// the bytes archived under it.
type recordingArchiver struct {
	puts map[string][]byte
}

func (r *recordingArchiver) Put(key string, data io.Reader) error {
	b, err := io.ReadAll(data)
	if err != nil {
		return err
	}
	if r.puts == nil {
		r.puts = map[string][]byte{}
	}
	r.puts[key] = b
	return nil
}

func TestArchiveStorage_WriteOnly(t *testing.T) {
	fake := &recordingArchiver{}
	s := NewArchiveStorage("glacier", fake)
	ctx := context.Background()

	require.NoError(t, s.Put("a", bytes.NewReader([]byte("one"))))
	require.NoError(t, s.PutWithContext(ctx, "b", bytes.NewReader([]byte("two"))))
	require.NoError(t, s.PutWithMetadata(ctx, "c", bytes.NewReader([]byte("three")),
		&common.Metadata{ContentType: "text/plain"}))
	assert.Equal(t, map[string][]byte{
		"a": []byte("one"),
		"b": []byte("two"),
		"c": []byte("three"),
	}, fake.puts)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	err := s.PutWithContext(cancelled, "d", bytes.NewReader([]byte("four")))
	require.ErrorIs(t, err, context.Canceled)
	err = s.PutWithMetadata(cancelled, "e", bytes.NewReader([]byte("five")), nil)
	require.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, fake.puts, "d")
	assert.NotContains(t, fake.puts, "e")

	rc, err := s.Get("a")
	assert.Error(t, err, "Get")
	assert.Nil(t, rc, "Get")
	rc, err = s.GetWithContext(ctx, "a")
	assert.Error(t, err, "GetWithContext")
	assert.Nil(t, rc, "GetWithContext")
	md, err := s.GetMetadata(ctx, "a")
	assert.Error(t, err, "GetMetadata")
	assert.Nil(t, md, "GetMetadata")
	assert.Error(t, s.UpdateMetadata(ctx, "a", &common.Metadata{}), "UpdateMetadata")
	assert.Error(t, s.Delete("a"), "Delete")
	assert.Error(t, s.DeleteWithContext(ctx, "a"), "DeleteWithContext")
	ok, err := s.Exists(ctx, "a")
	assert.Error(t, err, "Exists")
	assert.False(t, ok, "Exists")
	keys, err := s.List("")
	assert.Error(t, err, "List")
	assert.Nil(t, keys, "List")
	keys, err = s.ListWithContext(ctx, "")
	assert.Error(t, err, "ListWithContext")
	assert.Nil(t, keys, "ListWithContext")
	res, err := s.ListWithOptions(ctx, &common.ListOptions{})
	assert.Error(t, err, "ListWithOptions")
	assert.Nil(t, res, "ListWithOptions")
	assert.Error(t, s.Archive("a", &recordingArchiver{}), "Archive")

	assert.NoError(t, s.Close())
}

func TestIsArchiveOnly(t *testing.T) {
	assert.True(t, IsArchiveOnly(NewArchiveStorage("glacier", &recordingArchiver{})), "archive store")
	assert.False(t, IsArchiveOnly(NewMemoryStorage()), "memory store")
	assert.False(t, IsArchiveOnly(nil), "nil store")

	for _, typ := range []string{"glacier", "azurearchive", "Glacier", "AZUREARCHIVE"} {
		assert.True(t, IsArchiveOnlyType(typ), typ)
	}
	for _, typ := range []string{"s3", "azure", "memory", "local", ""} {
		assert.False(t, IsArchiveOnlyType(typ), typ)
	}
}

// assertArchiveBackendBuilt requires that the archive backend name is
// registered in this build and that the factory constructs it, in any case,
// as a write-only archive store; empty settings are a construction error, not
// a missing build.
func assertArchiveBackendBuilt(t *testing.T, name string, settings map[string]string) {
	t.Helper()
	require.True(t, factory.IsArchiverRegistered(name), "%s tag is on but its archiver is not registered", name)

	for _, typ := range []string{name, strings.ToUpper(name)} {
		s, err := CreateStorageBackendByType(typ, settings)
		require.NoError(t, err, typ)
		_, ok := s.(*ArchiveStorage)
		assert.True(t, ok, "%s: got %T, want *ArchiveStorage", typ, s)
		assert.True(t, IsArchiveOnly(s), "%s: not archive-only", typ)
	}

	s, err := CreateStorageBackendByType(name, map[string]string{})
	require.Error(t, err, "empty settings")
	assert.Nil(t, s, "empty settings")
	var nb *ArchiveBackendNotBuiltError
	assert.False(t, errors.As(err, &nb), "empty settings: got a not-built error: %v", err)
}

// assertArchiveBackendNotBuilt requires that the archive backend name is not
// registered in this build and that the factory refuses it, naming the build
// switch that would register it.
func assertArchiveBackendNotBuilt(t *testing.T, name, switchText string, settings map[string]string) {
	t.Helper()
	require.False(t, factory.IsArchiverRegistered(name), "%s tag is off but its archiver is registered", name)

	s, err := CreateStorageBackendByType(name, settings)
	require.Error(t, err)
	assert.Nil(t, s)
	assert.Contains(t, err.Error(), switchText)
	var nb *ArchiveBackendNotBuiltError
	require.True(t, errors.As(err, &nb), "got %T, want an ArchiveBackendNotBuiltError: %v", err, err)
	assert.Equal(t, name, nb.Backend)
}

// glacierTestSettings and azureArchiveTestSettings are placeholder settings
// that construct each archive backend without calling it.
var (
	glacierTestSettings      = map[string]string{"vaultName": "v", "region": "us-east-1"}
	azureArchiveTestSettings = map[string]string{"accountName": "acct", "accountKey": "a2V5", "containerName": "c"}
)
