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

package unix

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// unixPEPItemsRecorder records every wire CheckBatch request and allows only
// alice reading.
type unixPEPItemsRecorder struct {
	iampb.UnimplementedPEPServiceServer
	mu   sync.Mutex
	subs []string
}

func (s *unixPEPItemsRecorder) CheckBatch(_ context.Context, req *iampb.CheckBatchRequest) (*iampb.CheckBatchResponse, error) {
	s.mu.Lock()
	s.subs = append(s.subs, req.GetSubject().GetId())
	s.mu.Unlock()
	results := make([]bool, 0, len(req.GetResources()))
	for range req.GetResources() {
		results = append(results, req.GetSubject().GetId() == "alice" && req.GetAction() == "read")
	}
	return &iampb.CheckBatchResponse{Results: results}, nil
}

// TestTransport_PEPCheckBatchItemsOverUnixSocket drives the SDK PEP client
// over a real Unix socket: an item of another subject between two allowed
// items is decided as that subject.
func TestTransport_PEPCheckBatchItemsOverUnixSocket(t *testing.T) {
	serverTLS, clientTLS := unixTestTLS(t)
	socket := filepath.Join(t.TempDir(), "quicbaas.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	recorder := &unixPEPItemsRecorder{}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	iampb.RegisterPEPServiceServer(server, recorder)
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	defer func() {
		server.Stop()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	}()

	tr, err := New(&transport.Config{Address: socket, Timeout: 5 * time.Second, TLSConfig: clientTLS})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() {
		if err := tr.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	}()

	resp, err := iam.NewPEPClient(tr).CheckBatch(context.Background(), &iam.CheckBatchRequest{
		Requests: []iam.CheckRequest{
			{Subject: iam.CheckSubject{ID: "alice"}, Action: "read", Resource: "doc-1"},
			{Subject: iam.CheckSubject{ID: "bob"}, Action: "read", Resource: "doc-1"},
			{Subject: iam.CheckSubject{ID: "alice"}, Action: "read", Resource: "doc-2"},
		},
	})
	if err != nil {
		t.Fatalf("CheckBatch: %v", err)
	}
	got := make([]bool, 0, len(resp.Results))
	for _, r := range resp.Results {
		got = append(got, r.Allowed)
	}
	if want := []bool{true, false, true}; !slices.Equal(got, want) {
		t.Errorf("answers = %v, want %v", got, want)
	}
	if resp.AllAllowed || resp.AllowedCount != 2 || resp.DeniedCount != 1 {
		t.Errorf("totals = all %v, %d allowed, %d denied; want false, 2, 1", resp.AllAllowed, resp.AllowedCount, resp.DeniedCount)
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if want := []string{"alice", "bob", "alice"}; !slices.Equal(recorder.subs, want) {
		t.Errorf("server saw subjects %v, want %v", recorder.subs, want)
	}
}
