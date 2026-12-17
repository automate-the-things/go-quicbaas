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
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	orchestratorclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/workflowcrud"
)

// TestTransport_StartJobRefusesAWorkflowFileOverUnixSocket: a workflow_file
// names a path on the daemon's own disk. Over the Unix socket, as over every
// other transport, a start-job that names one is refused as invalid input
// before the service runs anything (the fixture's service has no StartJob).
func TestTransport_StartJobRefusesAWorkflowFileOverUnixSocket(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	serverTLS, clientTLS := unixTestTLS(t)
	socket := filepath.Join(t.TempDir(), "quicbaas.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	bindTenant := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return handler(tenantctx.WithTenant(ctx, workflowcrud.TenantID), req)
	}
	store := workflowcrud.NewStore()
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)), grpc.UnaryInterceptor(bindTenant))
	pb.RegisterOrchestratorServiceServer(server, grpcapi.NewOrchestratorServer(store.Agent(), log))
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

	resp, err := orchestratorclient.NewClient(tr).StartJob(context.Background(), &orchestratorclient.StartJobRequest{
		TenantID:     workflowcrud.TenantID,
		Description:  "build the thing",
		WorkflowFile: "/etc/passwd",
	})
	if err == nil {
		t.Fatalf("StartJob with a workflow_file: got %+v, want a refusal", resp)
	}
	if !errors.IsInvalidInput(err) {
		t.Fatalf("StartJob with a workflow_file: got %v, want invalid input", err)
	}
	if !strings.Contains(err.Error(), "workflow_file is not accepted") {
		t.Fatalf("StartJob with a workflow_file: got %v, want the workflow_file refusal", err)
	}
}
