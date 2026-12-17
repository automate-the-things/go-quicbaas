//go:build !integration

package server

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// recordingBatch is a BatchClient that records every batch and fails with
// err when it is set.
type recordingBatch struct {
	calls [][]transport.Op
	err   error
}

func (r *recordingBatch) ExecuteBatch(_ context.Context, ops []transport.Op, _ ...transport.WriteOption) (*transport.BatchResponse, error) {
	r.calls = append(r.calls, ops)
	if r.err != nil {
		return nil, r.err
	}
	return &transport.BatchResponse{}, nil
}

func (r *recordingBatch) ImportFile(context.Context, string, io.Reader, transport.ImportOptions) (*transport.ImportResult, error) {
	return nil, errors.New("not used")
}

func (r *recordingBatch) ImportBegin(context.Context, transport.ImportOptions) (string, error) {
	return "", errors.New("not used")
}

func (r *recordingBatch) ImportAppend(context.Context, string, uint64, []byte) error {
	return errors.New("not used")
}

func (r *recordingBatch) ImportCommit(context.Context, string) (*transport.ImportResult, error) {
	return nil, errors.New("not used")
}

func (r *recordingBatch) ImportAbort(context.Context, string) error {
	return errors.New("not used")
}

func putOps() []transport.Op {
	return []transport.Op{
		{Type: transport.OpPut, Key: []byte("a"), Value: []byte("1")},
		{Type: transport.OpDelete, Key: []byte("b")},
	}
}

func TestCatalogBatchTransactor_CommitsSuccessOpsAsOneBatch(t *testing.T) {
	fake := &recordingBatch{}
	txn := &catalogBatchTransactor{batch: fake}
	resp, err := txn.ExecuteTransaction(context.Background(), &transport.TransactionRequest{SuccessOps: putOps()})
	if err != nil {
		t.Fatalf("ExecuteTransaction() error = %v", err)
	}
	if resp == nil || !resp.Succeeded {
		t.Fatalf("ExecuteTransaction() = %+v, want Succeeded", resp)
	}
	if len(fake.calls) != 1 || len(fake.calls[0]) != 2 {
		t.Fatalf("ExecuteBatch calls = %v, want one batch of 2 ops", fake.calls)
	}
}

func TestCatalogBatchTransactor_FailureIsNotSuccess(t *testing.T) {
	errBatch := errors.New("batch rejected")
	fake := &recordingBatch{err: errBatch}
	txn := &catalogBatchTransactor{batch: fake}
	resp, err := txn.ExecuteTransaction(context.Background(), &transport.TransactionRequest{SuccessOps: putOps()})
	if !errors.Is(err, errBatch) {
		t.Fatalf("ExecuteTransaction() error = %v, want the batch error", err)
	}
	if resp != nil && resp.Succeeded {
		t.Fatal("ExecuteTransaction() reported Succeeded for a failed batch")
	}
}

// TestCatalogBatchTransactor_RefusesConditionalRequests gives the fallback a
// working key reader, as production does, holding every compared key, so a
// refusal can only come from the request check: an unsupported compare is
// refused before any key is read or any batch written.
func TestCatalogBatchTransactor_RefusesConditionalRequests(t *testing.T) {
	for name, req := range map[string]*transport.TransactionRequest{
		"mod revision compare":       {Compares: []transport.Compare{{Key: []byte("a"), Target: transport.CompareModRevision}}, SuccessOps: putOps()},
		"greater value compare":      {Compares: []transport.Compare{{Key: []byte("a"), Target: transport.CompareValue, Result: transport.CompareGreater}}, SuccessOps: putOps()},
		"version equal non-zero":     {Compares: []transport.Compare{{Key: []byte("a"), Target: transport.CompareVersion, Result: transport.CompareEqual, Version: 3}}, SuccessOps: putOps()},
		"version greater than 1":     {Compares: []transport.Compare{{Key: []byte("a"), Target: transport.CompareVersion, Result: transport.CompareGreater, Version: 1}}, SuccessOps: putOps()},
		"version less compare":       {Compares: []transport.Compare{{Key: []byte("a"), Target: transport.CompareVersion, Result: transport.CompareLess, Version: 0}}, SuccessOps: putOps()},
		"supported then unsupported": {Compares: []transport.Compare{valueCompare("a", "1"), {Key: []byte("a"), Target: transport.CompareModRevision}}, SuccessOps: putOps()},
		"failure ops":                {SuccessOps: putOps(), FailureOps: putOps()},
		"nil request":                nil,
	} {
		t.Run(name, func(t *testing.T) {
			fake := &recordingBatch{}
			reader := &mapReader{values: map[string][]byte{"a": []byte("1")}}
			txn := &catalogBatchTransactor{batch: fake, kv: reader}
			if _, err := txn.ExecuteTransaction(context.Background(), req); err == nil {
				t.Fatal("ExecuteTransaction() error = nil, want a refusal")
			}
			if len(reader.reads) != 0 {
				t.Fatalf("keys read %v, want none before the refusal", reader.reads)
			}
			if len(fake.calls) != 0 {
				t.Fatalf("ExecuteBatch called %d times, want 0", len(fake.calls))
			}
		})
	}
}

func TestCatalogBatchTransactor_EmptyRequestDoesNotWrite(t *testing.T) {
	fake := &recordingBatch{}
	txn := &catalogBatchTransactor{batch: fake}
	resp, err := txn.ExecuteTransaction(context.Background(), &transport.TransactionRequest{})
	if err != nil || resp == nil || !resp.Succeeded {
		t.Fatalf("ExecuteTransaction(empty) = %+v, %v, want Succeeded", resp, err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("ExecuteBatch called %d times, want 0", len(fake.calls))
	}
}

// mapReader is a catalogKeyReader over a map that fails with err when set.
// It records every key read.
type mapReader struct {
	values map[string][]byte
	err    error
	reads  []string
}

func (m *mapReader) Get(_ context.Context, key string, _ ...transport.ReadOption) ([]byte, error) {
	m.reads = append(m.reads, key)
	if m.err != nil {
		return nil, m.err
	}
	v, ok := m.values[key]
	if !ok {
		return nil, &transport.KeyNotFoundError{Key: key}
	}
	return v, nil
}

func absentCompare(key string) transport.Compare {
	return transport.Compare{Key: []byte(key), Target: transport.CompareVersion, Result: transport.CompareEqual, Version: 0}
}

// existsCompare is the guard the catalog's go-qrdb adapter adds to an
// expected empty value: the key's version is greater than 0.
func existsCompare(key string) transport.Compare {
	return transport.Compare{Key: []byte(key), Target: transport.CompareVersion, Result: transport.CompareGreater, Version: 0}
}

func valueCompare(key, value string) transport.Compare {
	return transport.Compare{Key: []byte(key), Target: transport.CompareValue, Result: transport.CompareEqual, Value: []byte(value)}
}

// TestCatalogBatchTransactor_ComparesGuardTheBatch: the fallback applies the
// batch only when every compare holds, and otherwise reports the
// transaction not succeeded without writing.
func TestCatalogBatchTransactor_ComparesGuardTheBatch(t *testing.T) {
	reader := &mapReader{values: map[string][]byte{"cat/a": []byte("v1"), "cat/e": {}}}
	for name, tc := range map[string]struct {
		compares []transport.Compare
		want     bool
	}{
		"value equal and key absent": {[]transport.Compare{valueCompare("cat/a", "v1"), absentCompare("cat/b")}, true},
		"value differs":              {[]transport.Compare{valueCompare("cat/a", "v0")}, false},
		"value expected, key absent": {[]transport.Compare{valueCompare("cat/b", "v1")}, false},
		"absence expected, present":  {[]transport.Compare{absentCompare("cat/a")}, false},
		"empty value, present empty": {[]transport.Compare{valueCompare("cat/e", ""), existsCompare("cat/e")}, true},
		"empty value, key absent":    {[]transport.Compare{valueCompare("cat/m", ""), existsCompare("cat/m")}, false},
		"existence expected, absent": {[]transport.Compare{existsCompare("cat/m")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &recordingBatch{}
			txn := &catalogBatchTransactor{batch: fake, kv: reader}
			resp, err := txn.ExecuteTransaction(context.Background(), &transport.TransactionRequest{Compares: tc.compares, SuccessOps: putOps()})
			if err != nil {
				t.Fatalf("ExecuteTransaction() error = %v", err)
			}
			if resp == nil || resp.Succeeded != tc.want {
				t.Fatalf("ExecuteTransaction() = %+v, want Succeeded %v", resp, tc.want)
			}
			wantCalls := 0
			if tc.want {
				wantCalls = 1
			}
			if len(fake.calls) != wantCalls {
				t.Fatalf("ExecuteBatch calls = %d, want %d", len(fake.calls), wantCalls)
			}
		})
	}
}

// TestCatalogBatchTransactor_CompareReadErrorFails: a read error other than
// key-not-found fails the transaction and writes nothing; it is never taken
// for an absent key.
func TestCatalogBatchTransactor_CompareReadErrorFails(t *testing.T) {
	errRead := errors.New("read failed")
	fake := &recordingBatch{}
	txn := &catalogBatchTransactor{batch: fake, kv: &mapReader{err: errRead}}
	_, err := txn.ExecuteTransaction(context.Background(), &transport.TransactionRequest{Compares: []transport.Compare{absentCompare("cat/a")}, SuccessOps: putOps()})
	if !errors.Is(err, errRead) {
		t.Fatalf("ExecuteTransaction() error = %v, want the read error", err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("ExecuteBatch called %d times, want 0", len(fake.calls))
	}
}

// blockingReader reports each read on reading, then waits for release and
// answers key-not-found.
type blockingReader struct {
	reading chan struct{}
	release chan struct{}
}

func (b *blockingReader) Get(_ context.Context, key string, _ ...transport.ReadOption) ([]byte, error) {
	b.reading <- struct{}{}
	<-b.release
	return nil, &transport.KeyNotFoundError{Key: key}
}

// TestCatalogBatchTransactor_RestoreWaitsForCompareAndCommit: a live
// restore that writes catalog keys while the fallback is between its
// compares and its batch waits until the batch has committed, so it can
// never install an entry the fallback already confirmed absent. A restore
// of keys outside the catalog does not wait.
func TestCatalogBatchTransactor_RestoreWaitsForCompareAndCommit(t *testing.T) {
	ctx := context.Background()
	catalogKey := catalog.DefaultQRDBNamespace + "cat:ns:a"
	reader := &blockingReader{reading: make(chan struct{}), release: make(chan struct{})}
	batch := &recordingBatch{}
	txn := &catalogBatchTransactor{batch: batch, kv: reader}
	type result struct {
		resp *transport.TransactionResponse
		err  error
	}
	txnDone := make(chan result, 1)
	go func() {
		resp, err := txn.ExecuteTransaction(ctx, &transport.TransactionRequest{
			Compares:   []transport.Compare{absentCompare(catalogKey)},
			SuccessOps: []transport.Op{{Type: transport.OpPut, Key: []byte(catalogKey), Value: []byte("created")}},
		})
		txnDone <- result{resp, err}
	}()
	<-reader.reading

	fake := &backupBatchFakeKV{backupFakeKV: newBackupFakeKV()}
	store := newBackupLiveStorage(func() (interfaces.KVStore, error) { return fake, nil }, nil)
	if err := store.WriteBatch(ctx, []backup.KeyValue{{Key: []byte("other/key"), Value: []byte("v")}}); err != nil {
		t.Fatalf("WriteBatch(non-catalog) error = %v", err)
	}

	restoreDone := make(chan error, 1)
	go func() {
		restoreDone <- store.WriteBatch(ctx, []backup.KeyValue{{Key: []byte(catalogKey), Value: []byte("restored")}})
	}()
	select {
	case err := <-restoreDone:
		t.Fatalf("catalog restore finished (error %v) between the fallback's compare and its commit", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(reader.release)
	got := <-txnDone
	if got.err != nil || got.resp == nil || !got.resp.Succeeded {
		t.Fatalf("ExecuteTransaction() = %+v, %v, want Succeeded", got.resp, got.err)
	}
	if err := <-restoreDone; err != nil {
		t.Fatalf("WriteBatch(catalog) error = %v", err)
	}
	if len(batch.calls) != 1 {
		t.Fatalf("fallback batches = %d, want 1", len(batch.calls))
	}
}

func TestCatalogBatchTransactor_FailedProbeFailsClosed(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Mode = config.ServerModeStandalone
	s := &Server{logger: buildTestLogger(t), config: cfg}
	errBatch := errors.New("batch plane down")
	fake := &recordingBatch{err: errBatch}
	txn, err := s.catalogTransactor(context.Background(), nil, fake, nil)
	if txn != nil {
		t.Fatalf("catalogTransactor() = %T, want nil", txn)
	}
	if !errors.Is(err, ErrCatalogNeedsQRDB) || !errors.Is(err, errBatch) {
		t.Fatalf("catalogTransactor() error = %v, want ErrCatalogNeedsQRDB and the probe error", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("probe batches = %d, want 1", len(fake.calls))
	}
	probe := fake.calls[0]
	if len(probe) != 2 || probe[0].Type != transport.OpPut || probe[1].Type != transport.OpDelete ||
		string(probe[0].Key) != catalogBatchProbeKey || string(probe[1].Key) != catalogBatchProbeKey {
		t.Fatalf("probe = %+v, want a put then a delete of %q", probe, catalogBatchProbeKey)
	}
}
