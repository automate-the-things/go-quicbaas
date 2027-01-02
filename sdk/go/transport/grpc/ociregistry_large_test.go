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
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/registrytest"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// handlerOCIRegistryServer serves Exchange from an in-process registry and,
// like the node, refuses a response body above images.ExchangeMaxBody.
type handlerOCIRegistryServer struct {
	pb.UnimplementedOCIRegistryServiceServer
	h http.Handler
}

func (s *handlerOCIRegistryServer) Exchange(ctx context.Context, req *pb.OCIRegistryExchangeRequest) (*pb.OCIRegistryExchangeResponse, error) {
	hr := httptest.NewRequestWithContext(ctx, req.GetMethod(), req.GetPath()+"?"+req.GetRawQuery(), bytes.NewReader(req.GetBody()))
	for _, h := range req.GetHeaders() {
		for _, v := range h.GetValues() {
			hr.Header.Add(h.GetName(), v)
		}
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, hr)
	body, _ := io.ReadAll(rec.Result().Body)
	if len(body) > images.ExchangeMaxBody {
		return nil, fmt.Errorf("response body exceeds %d bytes", images.ExchangeMaxBody)
	}
	out := &pb.OCIRegistryExchangeResponse{Status: int32(rec.Code), Body: body}
	for k, vs := range rec.Header() {
		out.Headers = append(out.Headers, &pb.OCIRegistryHeader{Name: k, Values: vs})
	}
	return out, nil
}

// connTransport sends the images exchange over a gRPC connection the way the
// gRPC transport does.
type connTransport struct {
	transport.Transport
	conn *grpc.ClientConn
}

func (c *connTransport) Request(ctx context.Context, _, method string, req interface{}) (interface{}, error) {
	return handleOCIRegistryRequest(ctx, c.conn, method, req)
}

// TestOCIRegistryHandler_LayerAboveExchangeCap pushes and pulls a 12 MiB
// layer through the gRPC exchange, each message under the exchange limit.
func TestOCIRegistryHandler_LayerAboveExchangeCap(t *testing.T) {
	reg := registrytest.New(images.ExchangeMaxBody)
	hs := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterOCIRegistryServiceServer(s, &handlerOCIRegistryServer{h: reg})
	}, grpc.MaxRecvMsgSize(ociExchangeMaxMsgSize), grpc.MaxSendMsgSize(ociExchangeMaxMsgSize)) // as the node's gRPC server
	conn := hs.dial(t)
	c, err := images.NewClient(images.ExchangeBaseURL,
		images.WithHTTPClient(&http.Client{Transport: images.NewExchangeRoundTripper(&connTransport{conn: conn})}))
	require.NoError(t, err)

	layer := bytes.Repeat([]byte("layer-bytes-"), 12<<20/12)
	ctx := context.Background()
	digest, err := c.PushBlob(ctx, "team/app", layer)
	require.NoError(t, err)
	got, err := c.GetBlob(ctx, "team/app", digest)
	require.NoError(t, err)
	require.True(t, bytes.Equal(got, layer), "pulled layer differs")

	maxReq, maxResp, patches, ranged := reg.Stats()
	require.LessOrEqual(t, maxReq, images.ExchangeMaxBody)
	require.LessOrEqual(t, maxResp, images.ExchangeMaxBody)
	require.GreaterOrEqual(t, patches, 2)
	require.GreaterOrEqual(t, ranged, 2)
}
