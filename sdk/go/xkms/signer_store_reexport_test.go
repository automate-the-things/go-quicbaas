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

package xkms_test

import (
	"log/slog"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssignstore "github.com/jeremyhahn/go-xkms/pkg/signing/store"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/xkms"
)

// Compile-time proof: NewSignerStore builds a SignerStorer on a qrdb
// DAOFactory.
var _ func(*slog.Logger, *qrdbsdk.DAOFactory) (*xkmssignstore.SignerStore, error) = xkms.NewSignerStore
var _ xkms.SignerStorer = (*xkmssignstore.SignerStore)(nil)

// Compile-time proof: the alias is the go-xkms interface itself.
var _ xkmssignstore.SignerStorer = xkms.SignerStorer(nil)

func TestSignerStore_IsTheGoXKMSStore(t *testing.T) {
	got := reflect.ValueOf(xkms.NewSignerStore).Pointer()
	want := reflect.ValueOf(xkmssignstore.NewSignerStore).Pointer()
	if got != want {
		t.Fatalf("xkms.NewSignerStore is not go-xkms store.NewSignerStore")
	}

	mem := kvstore.NewMemoryKVStore()
	// The pinned go-qrdb opens a named database (the signer store's
	// "signing") only through the factory's partitioned provider.
	daos := qrdbsdk.NewDAOFactoryWithConfig(&qrdbsdk.DAOFactoryConfig{
		KVStoreProvider:     func(uint64) kvstore.KVStore { return mem },
		PartitionedProvider: func(string, uint64) kvstore.KVStore { return mem },
	})
	s, err := xkms.NewSignerStore(nil, daos)
	if err != nil {
		t.Fatalf("NewSignerStore: %v", err)
	}
	if s == nil {
		t.Fatal("NewSignerStore returned nil")
	}
}
