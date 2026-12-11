//go:build !integration

package server

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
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

func TestCatalogBatchTransactor_RefusesConditionalRequests(t *testing.T) {
	for name, req := range map[string]*transport.TransactionRequest{
		"compares":    {Compares: []transport.Compare{{Key: []byte("a")}}, SuccessOps: putOps()},
		"failure ops": {SuccessOps: putOps(), FailureOps: putOps()},
		"nil request": nil,
	} {
		t.Run(name, func(t *testing.T) {
			fake := &recordingBatch{}
			txn := &catalogBatchTransactor{batch: fake}
			if _, err := txn.ExecuteTransaction(context.Background(), req); err == nil {
				t.Fatal("ExecuteTransaction() error = nil, want a refusal")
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

func TestCatalogBatchTransactor_FailedProbeFailsClosed(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Mode = config.ServerModeStandalone
	s := &Server{logger: buildTestLogger(t), config: cfg}
	errBatch := errors.New("batch plane down")
	fake := &recordingBatch{err: errBatch}
	txn, err := s.catalogTransactor(context.Background(), nil, fake)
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
