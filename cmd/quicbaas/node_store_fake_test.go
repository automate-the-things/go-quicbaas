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

package main

import (
	"context"
	"io"
	"sort"
	"strings"
	"sync"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// realOpenNodeKV is the production opener, kept for the tests that drive it.
var realOpenNodeKV = openNodeKV

// The CLI's unit tests have no node: every opened node store is a fresh
// fake node KV, unless a test installs its own.
func init() {
	openNodeKV = func() (nodeKVService, error) { return newFakeNodeKV(), nil }
}

// fakeNodeKV is a go-qrdb KV and batch client over a map: the stand-in
// for the embedded node in unit tests.
type fakeNodeKV struct {
	mu      sync.Mutex
	data    map[string][]byte
	getErr  error
	scanErr error
	batches int
}

func newFakeNodeKV() *fakeNodeKV { return &fakeNodeKV{data: map[string][]byte{}} }

func (f *fakeNodeKV) KV() quicbaas.QRDBKVClient       { return f }
func (f *fakeNodeKV) Batch() quicbaas.QRDBBatchClient { return f }

func (f *fakeNodeKV) Put(_ context.Context, key string, value []byte, _ ...qrdbtransport.WriteOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[key] = append([]byte(nil), value...)
	return nil
}

func (f *fakeNodeKV) Get(_ context.Context, key string, _ ...qrdbtransport.ReadOption) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	v, ok := f.data[key]
	if !ok {
		return nil, &qrdbtransport.KeyNotFoundError{Key: key}
	}
	return append([]byte(nil), v...), nil
}

func (f *fakeNodeKV) Delete(_ context.Context, key string, _ ...qrdbtransport.WriteOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.data, key)
	return nil
}

func (f *fakeNodeKV) List(_ context.Context, prefix string, _ ...qrdbtransport.ReadOption) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.data {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

func (f *fakeNodeKV) Scan(_ context.Context, prefix string, _ ...qrdbtransport.ReadOption) (map[string][]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.scanErr != nil {
		return nil, f.scanErr
	}
	out := map[string][]byte{}
	for k, v := range f.data {
		if strings.HasPrefix(k, prefix) {
			out[k] = append([]byte(nil), v...)
		}
	}
	return out, nil
}

func (f *fakeNodeKV) Exists(_ context.Context, key string, _ ...qrdbtransport.ReadOption) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.data[key]
	return ok, nil
}

func (f *fakeNodeKV) ExecuteBatch(_ context.Context, ops []qrdbtransport.Op, _ ...qrdbtransport.WriteOption) (*qrdbtransport.BatchResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches++
	for _, op := range ops {
		switch op.Type {
		case qrdbtransport.OpPut:
			f.data[string(op.Key)] = append([]byte(nil), op.Value...)
		case qrdbtransport.OpDelete:
			delete(f.data, string(op.Key))
		}
	}
	return &qrdbtransport.BatchResponse{}, nil
}

func (f *fakeNodeKV) ImportFile(context.Context, string, io.Reader, qrdbtransport.ImportOptions) (*qrdbtransport.ImportResult, error) {
	return &qrdbtransport.ImportResult{}, nil
}

// installFakeNode makes every node store a test opens share node, and
// restores the per-open fake when the test ends.
func installFakeNode(t interface{ Cleanup(func()) }, node *fakeNodeKV) {
	prev := openNodeKV
	openNodeKV = func() (nodeKVService, error) { return node, nil }
	t.Cleanup(func() { openNodeKV = prev })
}
