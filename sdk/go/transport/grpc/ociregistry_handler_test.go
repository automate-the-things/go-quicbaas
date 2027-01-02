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
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
)

// stubOCIRegistryServer records the last Exchange and answers with a fixed
// response.
type stubOCIRegistryServer struct {
	pb.UnimplementedOCIRegistryServiceServer
	got *pb.OCIRegistryExchangeRequest
}

func (s *stubOCIRegistryServer) Exchange(_ context.Context, req *pb.OCIRegistryExchangeRequest) (*pb.OCIRegistryExchangeResponse, error) {
	s.got = req
	return &pb.OCIRegistryExchangeResponse{
		Status: http.StatusAccepted,
		Headers: []*pb.OCIRegistryHeader{
			{Name: "Location", Values: []string{"/v2/team/app/blobs/uploads/u1"}},
			{Name: "Docker-Upload-Uuid", Values: []string{"u1"}},
		},
		Body: []byte("accepted"),
	}, nil
}

func TestOCIRegistryHandler_ExchangeOverConnection(t *testing.T) {
	stub := &stubOCIRegistryServer{}
	hs := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterOCIRegistryServiceServer(s, stub)
	})
	conn := hs.dial(t)

	out, err := handleOCIRegistryRequest(context.Background(), conn, images.ExchangeMethod, &images.ExchangeRequest{
		Method:   http.MethodPost,
		Path:     "/v2/team/app/blobs/uploads/",
		RawQuery: "mount=sha256:abc&from=other/app",
		Header:   http.Header{"Content-Type": []string{"application/octet-stream"}, "X-Multi": []string{"a", "b"}},
		Body:     []byte("layer"),
	})
	require.NoError(t, err)

	require.NotNil(t, stub.got)
	require.Equal(t, http.MethodPost, stub.got.GetMethod())
	require.Equal(t, "/v2/team/app/blobs/uploads/", stub.got.GetPath())
	require.Equal(t, "mount=sha256:abc&from=other/app", stub.got.GetRawQuery())
	require.Equal(t, []byte("layer"), stub.got.GetBody())
	sent := http.Header{}
	for _, h := range stub.got.GetHeaders() {
		for _, v := range h.GetValues() {
			sent.Add(h.GetName(), v)
		}
	}
	require.Equal(t, "application/octet-stream", sent.Get("Content-Type"))
	require.Equal(t, []string{"a", "b"}, sent.Values("X-Multi"))

	resp, ok := out.(*images.ExchangeResponse)
	require.True(t, ok, "%T", out)
	require.Equal(t, http.StatusAccepted, resp.Status)
	require.Equal(t, "/v2/team/app/blobs/uploads/u1", resp.Header.Get("Location"))
	require.Equal(t, "u1", resp.Header.Get("Docker-Upload-Uuid"))
	require.Equal(t, []byte("accepted"), resp.Body)
}

func TestOCIRegistryHandler_RefusesBadInput(t *testing.T) {
	hs := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterOCIRegistryServiceServer(s, &stubOCIRegistryServer{})
	})
	conn := hs.dial(t)

	_, err := handleOCIRegistryRequest(context.Background(), conn, "Other", &images.ExchangeRequest{Path: "/v2/"})
	require.Error(t, err)
	_, err = handleOCIRegistryRequest(context.Background(), conn, images.ExchangeMethod, "not a request")
	require.Error(t, err)
}

// bigBodyOCIRegistryServer answers every Exchange with a body of size bytes.
type bigBodyOCIRegistryServer struct {
	pb.UnimplementedOCIRegistryServiceServer
	size int
}

func (s *bigBodyOCIRegistryServer) Exchange(context.Context, *pb.OCIRegistryExchangeRequest) (*pb.OCIRegistryExchangeResponse, error) {
	return &pb.OCIRegistryExchangeResponse{Status: http.StatusOK, Body: make([]byte, s.size)}, nil
}

// A download above gRPC's default 4 MiB receive limit but within the
// exchange budget reaches the caller.
func TestOCIRegistryHandler_ReceivesUpToExchangeLimit(t *testing.T) {
	const size = 5 << 20
	hs := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterOCIRegistryServiceServer(s, &bigBodyOCIRegistryServer{size: size})
	})
	conn := hs.dial(t)

	out, err := handleOCIRegistryRequest(context.Background(), conn, images.ExchangeMethod, &images.ExchangeRequest{
		Method: http.MethodGet,
		Path:   "/v2/team/app/blobs/sha256:abc",
	})
	require.NoError(t, err)
	resp, ok := out.(*images.ExchangeResponse)
	require.True(t, ok, "%T", out)
	require.Len(t, resp.Body, size)
}
