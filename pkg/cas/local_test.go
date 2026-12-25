// Copyright (c) 2026 Jeremy Hahn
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

package cas

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// localStore is a store with go-qrdb's batch contract: a batch lands whole
// or, when it fails, not at all.
type localStore struct {
	mu      sync.Mutex
	data    map[string][]byte
	batches int
	getErr  error
	putErr  error
}

func (s *localStore) Get(_ context.Context, key string, _ ...transport.ReadOption) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return nil, s.getErr
	}
	v, ok := s.data[key]
	if !ok {
		return nil, &transport.KeyNotFoundError{Key: key}
	}
	return v, nil
}

func (s *localStore) ExecuteBatch(_ context.Context, ops []transport.Op, _ ...transport.WriteOption) (*transport.BatchResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches++
	if s.putErr != nil {
		return nil, s.putErr
	}
	if s.data == nil {
		s.data = map[string][]byte{}
	}
	for _, op := range ops {
		if op.Type == transport.OpDelete {
			delete(s.data, string(op.Key))
			continue
		}
		s.data[string(op.Key)] = op.Value
	}
	return &transport.BatchResponse{}, nil
}

func newLocal(t *testing.T, s *localStore) *LocalTransactor {
	t.Helper()
	tx, err := NewLocalTransactor(s, s)
	if err != nil {
		t.Fatalf("NewLocalTransactor() error = %v", err)
	}
	return tx
}

func put(key, value string) transport.Op {
	return transport.Op{Type: transport.OpPut, Key: []byte(key), Value: []byte(value)}
}

func absent(key string) transport.Compare {
	return transport.Compare{Key: []byte(key), Target: transport.CompareCreateRevision, Result: transport.CompareEqual}
}

func TestNewLocalTransactor_NeedsBothPlanes(t *testing.T) {
	s := &localStore{}
	if _, err := NewLocalTransactor(nil, s); err == nil {
		t.Error("a transactor without a reader was built")
	}
	if _, err := NewLocalTransactor(s, nil); err == nil {
		t.Error("a transactor without a batch plane was built")
	}
}

func TestLocalTransactor_BranchCommitsAsOneBatch(t *testing.T) {
	s := &localStore{data: map[string][]byte{"gone": []byte("x")}}
	tx := newLocal(t, s)
	req := &transport.TransactionRequest{
		Compares:   []transport.Compare{absent("a")},
		SuccessOps: []transport.Op{put("a", "1"), put("b", "2"), {Type: transport.OpDelete, Key: []byte("gone")}},
		FailureOps: []transport.Op{put("lost", "1")},
	}
	resp, err := tx.ExecuteTransaction(context.Background(), req)
	if err != nil || !resp.Succeeded {
		t.Fatalf("first transaction = %+v, %v; want success", resp, err)
	}
	if s.batches != 1 || string(s.data["a"]) != "1" || string(s.data["b"]) != "2" || s.data["gone"] != nil {
		t.Fatalf("store = %q after %d batches, want the whole branch in one", s.data, s.batches)
	}
	resp, err = tx.ExecuteTransaction(context.Background(), req)
	if err != nil || resp.Succeeded {
		t.Fatalf("second transaction = %+v, %v; want the failure branch", resp, err)
	}
	if string(s.data["lost"]) != "1" {
		t.Fatal("the failure branch was not applied")
	}
}

func TestLocalTransactor_FailedCommitWritesNothing(t *testing.T) {
	down := errors.New("disk full")
	s := &localStore{putErr: down}
	_, err := newLocal(t, s).ExecuteTransaction(context.Background(), &transport.TransactionRequest{
		SuccessOps: []transport.Op{put("a", "1"), put("b", "2")},
	})
	if !errors.Is(err, down) {
		t.Fatalf("error = %v, want the store's", err)
	}
	if len(s.data) != 0 {
		t.Fatalf("store = %q, want nothing written", s.data)
	}
}

func TestLocalTransactor_UnsupportedOpWritesNothing(t *testing.T) {
	s := &localStore{}
	_, err := newLocal(t, s).ExecuteTransaction(context.Background(), &transport.TransactionRequest{
		SuccessOps: []transport.Op{put("a", "1"), {Type: transport.OpGet, Key: []byte("b")}},
	})
	if !errors.Is(err, ErrLocalTransactorUnsupported) {
		t.Fatalf("error = %v, want ErrLocalTransactorUnsupported", err)
	}
	if s.batches != 0 {
		t.Fatal("an operation before the refused one was written")
	}
}

func TestLocalTransactor_UnreadableKeyIsAFault(t *testing.T) {
	down := errors.New("store down")
	s := &localStore{getErr: down}
	_, err := newLocal(t, s).ExecuteTransaction(context.Background(), &transport.TransactionRequest{
		Compares:   []transport.Compare{absent("a")},
		FailureOps: []transport.Op{put("a", "1")},
	})
	if !errors.Is(err, down) || s.batches != 0 {
		t.Fatalf("error = %v after %d batches, want the store's error and no write", err, s.batches)
	}
}

func TestLocalTransactor_ConcurrentCreatesOneWins(t *testing.T) {
	tx := newLocal(t, &localStore{})
	const writers = 32
	var wg sync.WaitGroup
	wins := make(chan struct{}, writers)
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := tx.ExecuteTransaction(context.Background(), &transport.TransactionRequest{
				Compares:   []transport.Compare{absent("k")},
				SuccessOps: []transport.Op{put("k", "v")},
			})
			if err != nil {
				t.Errorf("ExecuteTransaction() error = %v", err)
				return
			}
			if resp.Succeeded {
				wins <- struct{}{}
			}
		}()
	}
	wg.Wait()
	if len(wins) != 1 {
		t.Fatalf("%d writers created the key, want 1", len(wins))
	}
}

func TestWriterCommit_WritesAllUnderEveryGuard(t *testing.T) {
	s := &localStore{data: map[string][]byte{"held": []byte("1"), "gone": []byte("1")}}
	w := &Writer{tx: newLocal(t, s), wrap: func(_ string, err error) error { return err }}
	ctx := context.Background()
	held := map[string][]byte{"held": []byte("1"), "gone": []byte("1"), "new": nil}
	next := map[string][]byte{"held": []byte("2"), "gone": nil, "new": []byte("1")}
	if ok, err := w.Commit(ctx, held, next); err != nil || !ok {
		t.Fatalf("Commit() = %v, %v; want it to commit", ok, err)
	}
	if _, kept := s.data["gone"]; kept || string(s.data["held"]) != "2" || string(s.data["new"]) != "1" {
		t.Fatalf("store after Commit() = %q", s.data)
	}
	// Every guard is stale now: nothing is written.
	if ok, err := w.Commit(ctx, held, map[string][]byte{"gone": []byte("3")}); err != nil || ok {
		t.Fatalf("stale Commit() = %v, %v; want it to lose", ok, err)
	}
	if _, err := w.Commit(ctx, nil, map[string][]byte{"new": []byte("3")}); !errors.Is(err, ErrUnguarded) {
		t.Fatalf("Commit() of an unguarded key: error = %v, want ErrUnguarded", err)
	}
	if s.batches != 1 {
		t.Fatalf("batches = %d, want 1", s.batches)
	}
}
