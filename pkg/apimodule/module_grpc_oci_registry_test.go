//go:build rest

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC

package apimodule

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// TestModuleRegisterGRPC_ServesOCIRegistryPublicly checks that the module's
// gRPC surface carries /v2 exchanges into the REST server's registry route,
// with no platform token, and lists Exchange as public.
func TestModuleRegisterGRPC_ServesOCIRegistryPublicly(t *testing.T) {
	srv := newModuleRESTServer(t)
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithRESTServer(func() *restapi.Server { return srv }))
	require.NoError(t, err)

	require.Contains(t, m.PublicGRPCMethods(), "/quicbaas.ociregistry.v1.OCIRegistryService/Exchange")

	client := pb.NewOCIRegistryServiceClient(startBufconnModule(t, m))

	// No registry handler composed: 503 with the OCI UNAVAILABLE body.
	resp, err := client.Exchange(context.Background(), &pb.OCIRegistryExchangeRequest{Method: http.MethodGet, Path: "/v2/"})
	require.NoError(t, err)
	require.Equal(t, int32(http.StatusServiceUnavailable), resp.GetStatus(), string(resp.GetBody()))
	var body struct {
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(resp.GetBody(), &body))
	require.Len(t, body.Errors, 1)
	require.Equal(t, "UNAVAILABLE", body.Errors[0].Code)

	stub := &ociPathStub{}
	srv.SetOCIRegistryHandler(stub)

	resp, err = client.Exchange(context.Background(), &pb.OCIRegistryExchangeRequest{Method: http.MethodGet, Path: "/v2/"})
	require.NoError(t, err)
	require.Equal(t, int32(ociStubStatus), resp.GetStatus())
	require.Equal(t, "GET /v2/", stub.last)

	resp, err = client.Exchange(context.Background(), &pb.OCIRegistryExchangeRequest{Method: http.MethodPut, Path: "/v2/r/blobs/uploads/x"})
	require.NoError(t, err)
	require.Equal(t, int32(ociStubStatus), resp.GetStatus())
	require.Equal(t, "PUT /v2/r/blobs/uploads/x", stub.last)
}
