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

package grpc

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// stallingIAMServer never answers CreateTenant: it waits until the client
// gives up.
type stallingIAMServer struct {
	iampb.UnimplementedIAMServiceServer
}

func (stallingIAMServer) CreateTenant(ctx context.Context, _ *iampb.CreateTenantRequest) (*iampb.Tenant, error) {
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

func newStallingIAMHandler(t *testing.T, timeout time.Duration) *iamHandler {
	t.Helper()
	srv := newHandlerServer(t, func(s *grpc.Server) {
		iampb.RegisterIAMServiceServer(s, stallingIAMServer{})
	})
	h := newIAMHandler(srv.dial(t))
	h.timeout = timeout
	return h
}

func createTenantReq() map[string]interface{} {
	return map[string]interface{}{"id": "t1", "name": "tenant"}
}

// A call whose context has no deadline is bounded by the handler's timeout.
func TestIAMHandler_CallWithoutDeadlineIsBounded(t *testing.T) {
	h := newStallingIAMHandler(t, 200*time.Millisecond)

	start := time.Now()
	_, err := h.handleRequest(context.Background(), "quicbaas.IAM.Tenant", "Create", createTenantReq())
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected an error from a server that never answers")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("call took %v, want it bounded near 200ms", elapsed)
	}
}

// A deadline the caller set is kept, not replaced by the handler's bound.
func TestIAMHandler_CallerDeadlineKept(t *testing.T) {
	h := newStallingIAMHandler(t, time.Hour)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := h.handleRequest(ctx, "quicbaas.IAM.Tenant", "Create", createTenantReq())
	if err == nil {
		t.Fatal("expected an error from a server that never answers")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("call took %v, want the caller's 200ms deadline", elapsed)
	}
}

func TestIAMHandler_DefaultCallTimeout(t *testing.T) {
	if got := (&iamHandler{}).callTimeout(); got != defaultIAMCallTimeout {
		t.Fatalf("callTimeout() = %v, want %v", got, defaultIAMCallTimeout)
	}
	if defaultIAMCallTimeout <= 0 {
		t.Fatal("defaultIAMCallTimeout must bound the call")
	}
}
