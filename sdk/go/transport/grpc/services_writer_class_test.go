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
	stderrors "errors"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// servicesConnTransport sends the services client's requests over conn and
// types their errors as requestWithRetry does.
type servicesConnTransport struct {
	transport.Transport
	conn *grpc.ClientConn
}

func (c *servicesConnTransport) Request(ctx context.Context, _, method string, req interface{}) (interface{}, error) {
	resp, err := handleServicesRequest(ctx, c.conn, method, req)
	if err != nil {
		return nil, typedError(err)
	}
	return resp, nil
}

// TestGRPCServices_WriterClassRefused drives the services client, class api,
// over gRPC: every write to a service the descriptor class manages is refused
// with the typed *WriterClassRefusedError naming the object and both classes,
// the service left as it was.
func TestGRPCServices_WriterClassRefused(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	// Each Resolver call makes a fresh store: the server and the test share
	// this one.
	resolve := rt.Resolver(t)
	lis := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		return h(tenantctx.WithTenant(ctx, "acme"), req)
	}))
	pb.RegisterServicesServiceServer(server, grpcapi.NewServicesServer(service.NewServicesService(resolve)))
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client := servicesclient.NewClient(&servicesConnTransport{conn: conn})
	acme := tenantctx.WithTenant(context.Background(), "acme")

	// The descriptor class manages "legacy": stored through the plane the
	// server serves, under that class.
	plane, err := resolve(acme)
	require.NoError(t, err)
	descriptor := writerclass.WithWriter(acme, writerclass.Record{Class: writerclass.ClassDescriptor})
	_, err = plane.Deploy(descriptor, "acme", rt.Sign(t, "acme", "legacy"))
	require.NoError(t, err)
	before, err := plane.Get(acme, "acme", "legacy")
	require.NoError(t, err)

	for _, verb := range []struct {
		name string
		op   string
		call func() error
	}{
		{"stop", "update", func() error { _, err := client.Stop(acme, "legacy"); return err }},
		{"restart", "update", func() error { _, err := client.Restart(acme, "legacy"); return err }},
		// Undeploy's first class write moves the service to undeploying.
		{"undeploy", "update", func() error { return client.Undeploy(acme, "legacy") }},
	} {
		t.Run(verb.name, func(t *testing.T) {
			err := verb.call()
			require.Error(t, err)
			var refused *sdkerrors.WriterClassRefusedError
			require.True(t, stderrors.As(err, &refused), "the refusal is typed: %v", err)
			assert.True(t, sdkerrors.IsWriterClassRefused(err))
			assert.True(t, sdkerrors.IsConflict(err), "the refusal is a conflict")
			assert.Equal(t, verb.op, refused.WriteOp)
			assert.Equal(t, "legacy", refused.Name)
			assert.Equal(t, sdkerrors.WriterClassRecord{Class: "descriptor"}, refused.Held)
			assert.Equal(t, sdkerrors.WriterClassRecord{Class: "api"}, refused.Writer)

			after, err := plane.Get(acme, "acme", "legacy")
			require.NoError(t, err, "a refused write leaves the service")
			assert.Equal(t, before.State, after.State, "a refused write changes no state")
			assert.Equal(t, before.Writer, after.Writer, "a refused write changes no class")
		})
	}

	// Another error passes through untyped.
	_, err = client.Stop(acme, "missing")
	require.Error(t, err)
	assert.False(t, sdkerrors.IsWriterClassRefused(err))
}
