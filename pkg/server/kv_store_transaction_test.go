//go:build !integration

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
	"strings"
	"testing"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// committer is the guarded multi-key commit a project rename discovers by
// assertion.
type committer interface {
	CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error)
}

// recordingTransactionClient is a go-qrdb TransactionClient double that
// records every transaction it is handed and answers with a scripted result.
type recordingTransactionClient struct {
	requests  []*transport.TransactionRequest
	succeeded bool
	err       error
}

func (c *recordingTransactionClient) ExecuteTransaction(_ context.Context, req *transport.TransactionRequest, _ ...transport.WriteOption) (*transport.TransactionResponse, error) {
	c.requests = append(c.requests, req)
	if c.err != nil {
		return nil, c.err
	}
	return &transport.TransactionResponse{Succeeded: c.succeeded}, nil
}

func TestGuardedSDKKVStore_CommitIfCurrentIsOneTransaction(t *testing.T) {
	client := &recordingTransactionClient{succeeded: true}
	store := &guardedSDKKVStore{tx: client}
	guards := map[string][]byte{"name/new": []byte("hold"), "record/1": []byte("old")}
	puts := map[string][]byte{"name/new": []byte("1"), "record/1": []byte("new")}

	committed, err := store.CommitIfCurrent(context.Background(), guards, puts)
	if err != nil || !committed {
		t.Fatalf("CommitIfCurrent = (%v, %v), want (true, nil)", committed, err)
	}
	if len(client.requests) != 1 {
		t.Fatalf("ExecuteTransaction called %d times, want 1", len(client.requests))
	}
	req := client.requests[0]
	if len(req.Compares) != len(guards) {
		t.Fatalf("got %d compares, want %d", len(req.Compares), len(guards))
	}
	for _, cmp := range req.Compares {
		want, ok := guards[string(cmp.Key)]
		if !ok {
			t.Fatalf("compare on unexpected key %q", cmp.Key)
		}
		if cmp.Target != transport.CompareValue || cmp.Result != transport.CompareEqual || string(cmp.Value) != string(want) {
			t.Errorf("compare on %q = (%v, %v, %q), want value-equal %q", cmp.Key, cmp.Target, cmp.Result, cmp.Value, want)
		}
	}
	if len(req.SuccessOps) != len(puts) {
		t.Fatalf("got %d success ops, want %d", len(req.SuccessOps), len(puts))
	}
	for _, op := range req.SuccessOps {
		want, ok := puts[string(op.Key)]
		if !ok {
			t.Fatalf("success op on unexpected key %q", op.Key)
		}
		if op.Type != transport.OpPut || string(op.Value) != string(want) {
			t.Errorf("success op on %q = (%v, %q), want put %q", op.Key, op.Type, op.Value, want)
		}
	}
	if len(req.FailureOps) != 0 {
		t.Errorf("got %d failure ops, want none", len(req.FailureOps))
	}
}

func TestGuardedSDKKVStore_CommitIfCurrentReportsALostGuard(t *testing.T) {
	store := &guardedSDKKVStore{tx: &recordingTransactionClient{succeeded: false}}

	committed, err := store.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("stale")}, map[string][]byte{"k": []byte("next")})
	if err != nil || committed {
		t.Fatalf("CommitIfCurrent = (%v, %v), want (false, nil)", committed, err)
	}
}

func TestGuardedSDKKVStore_CommitIfCurrentReturnsTheSDKError(t *testing.T) {
	cause := errors.New("not leader")
	store := &guardedSDKKVStore{tx: &recordingTransactionClient{err: cause}}

	committed, err := store.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if !errors.Is(err, cause) || committed {
		t.Fatalf("CommitIfCurrent = (%v, %v), want (false, the SDK's error)", committed, err)
	}
	if !strings.Contains(err.Error(), "guarded commit") {
		t.Fatalf("CommitIfCurrent error %q does not name the failed operation", err)
	}
}

// nilResponseTransactionClient answers a transaction with neither a response
// nor an error: a broken client, never read as a commit.
type nilResponseTransactionClient struct{}

func (nilResponseTransactionClient) ExecuteTransaction(context.Context, *transport.TransactionRequest, ...transport.WriteOption) (*transport.TransactionResponse, error) {
	return nil, nil
}

func TestGuardedSDKKVStore_CommitIfCurrentRefusesANilResponse(t *testing.T) {
	store := &guardedSDKKVStore{tx: nilResponseTransactionClient{}}

	committed, err := store.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if err == nil || committed {
		t.Fatalf("CommitIfCurrent with no response = (%v, %v), want (false, an error)", committed, err)
	}
}

func TestGuardedSDKKVStore_CommitIfCurrentRefusesWithoutATransactionClient(t *testing.T) {
	store := &guardedSDKKVStore{}

	committed, err := store.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if !errors.Is(err, kvstore.ErrNoTransaction) || committed {
		t.Fatalf("CommitIfCurrent without a client = (%v, %v), want (false, ErrNoTransaction)", committed, err)
	}
}

// TestSDKKVStore_EmbeddedNodeCommitsIfCurrent runs the commit through
// newSDKKVStore on a real standalone node: the commit applies while every guard
// holds and writes nothing once one has changed.
func TestSDKKVStore_EmbeddedNodeCommitsIfCurrent(t *testing.T) {
	store := createTestSDKKVStore(t)
	kv, ok := store.(committer)
	if !ok {
		t.Fatalf("%T over the embedded transport does not expose CommitIfCurrent", store)
	}
	ctx := context.Background()
	if err := store.Put(ctx, "tx-a", []byte("a1")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := store.Put(ctx, "tx-b", []byte("b1")); err != nil {
		t.Fatalf("Put: %v", err)
	}

	committed, err := kv.CommitIfCurrent(ctx,
		map[string][]byte{"tx-a": []byte("a1"), "tx-b": []byte("b1")},
		map[string][]byte{"tx-a": []byte("a2"), "tx-b": []byte("b2")})
	if err != nil || !committed {
		t.Fatalf("commit on held values = (%v, %v), want (true, nil)", committed, err)
	}
	committed, err = kv.CommitIfCurrent(ctx,
		map[string][]byte{"tx-a": []byte("a2"), "tx-b": []byte("b1")},
		map[string][]byte{"tx-a": []byte("a3"), "tx-b": []byte("b3")})
	if err != nil || committed {
		t.Fatalf("commit on a stale guard = (%v, %v), want (false, nil)", committed, err)
	}
	for key, want := range map[string]string{"tx-a": "a2", "tx-b": "b2"} {
		got, err := store.Get(ctx, key)
		if err != nil || string(got) != want {
			t.Fatalf("Get(%s) = (%q, %v), want (%s, nil)", key, got, err, want)
		}
	}
}

// TestSDKKVStore_BaseStoreDoesNotPromoteTheCommit: a transport without the
// guarded verbs yields a store without a commit, never an emulated one.
func TestSDKKVStore_BaseStoreDoesNotPromoteTheCommit(t *testing.T) {
	if _, ok := any(&sdkKVStore{}).(committer); ok {
		t.Fatal("the unguarded sdkKVStore exposes CommitIfCurrent")
	}
}

// staticTenantResolver resolves every tenant to one store.
type staticTenantResolver struct{ store interfaces.KVStore }

func (r staticTenantResolver) Resolve(context.Context, string) (interfaces.KVStore, error) {
	return r.store, nil
}

func TestTenantRoutingKVStore_CommitIfCurrentForwardsOrRefuses(t *testing.T) {
	client := &recordingTransactionClient{succeeded: true}
	routed := &tenantRoutingKVStore{resolver: staticTenantResolver{store: &guardedSDKKVStore{tx: client}}}
	committed, err := routed.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if err != nil || !committed || len(client.requests) != 1 {
		t.Fatalf("forwarded commit = (%v, %v) with %d transactions, want (true, nil) with 1", committed, err, len(client.requests))
	}

	bare := &tenantRoutingKVStore{resolver: staticTenantResolver{store: &sdkKVStore{}}}
	committed, err = bare.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if !errors.Is(err, kvstore.ErrNoTransaction) || committed {
		t.Fatalf("commit on a store without a transaction = (%v, %v), want (false, ErrNoTransaction)", committed, err)
	}
}
