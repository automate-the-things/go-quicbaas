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

	"google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	apigrpc "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/appcredstest"
)

// iamHandlerTransport routes a client's requests through the IAM handler and
// types the error as Transport.Request does.
type iamHandlerTransport struct {
	transport.Transport
	handler *iamHandler
}

func (h iamHandlerTransport) Request(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
	resp, err := h.handler.handleRequest(ctx, service, method, req)
	return resp, typedError(err)
}

// TestIAMHandler_ValidateAppCredentials runs the shared scenario against the
// real gRPC IAM server.
func TestIAMHandler_ValidateAppCredentials(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	fixture := appcredstest.New(t)
	bindTenant := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return handler(tenantctx.WithTenant(ctx, appcredstest.Tenant), req)
	}
	srv := newHandlerServer(t, func(s *grpc.Server) {
		adapter := apigrpc.NewIAMServiceAdapter(nil, nil, nil, fixture.Apps, nil, nil)
		iampb.RegisterIAMServiceServer(s, apigrpc.NewIAMServer(adapter, log))
	}, grpc.UnaryInterceptor(bindTenant))

	client := iamsdk.NewAppClient(iamHandlerTransport{handler: newIAMHandler(srv.dial(t))})
	fixture.Check(context.Background(), t, client)
}
