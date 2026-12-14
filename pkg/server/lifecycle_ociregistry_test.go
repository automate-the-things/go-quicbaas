//go:build !integration

package server

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

type ociBuilderCall struct {
	objects         service.ObjectStorageService
	trustDomain     string
	allowUnattested bool
}

func withOCIRegistryBuilder(t *testing.T, b OCIRegistryBuilder) {
	t.Helper()
	orig := newOCIRegistryHandler
	t.Cleanup(func() { SetOCIRegistryBuilder(orig) })
	SetOCIRegistryBuilder(b)
}

func recordingOCIBuilder(calls *[]ociBuilderCall) OCIRegistryBuilder {
	return func(objects service.ObjectStorageService, trustDomain string, allowUnattested bool) (http.Handler, error) {
		*calls = append(*calls, ociBuilderCall{objects, trustDomain, allowUnattested})
		return http.NotFoundHandler(), nil
	}
}

func ociRegistryTestServer(t *testing.T, objects service.ObjectStorageService, trustDomain string, allowUnattested bool) *Server {
	t.Helper()
	srv := newTestServer(t)
	srv.config = &config.Config{}
	srv.config.IAM.SPIFFETrustDomain = trustDomain
	srv.config.OCIRegistry.AllowUnattested = allowUnattested
	srv.quicBaaSService = &mocks.MockQuicBaaS{
		ObjectStorageServiceFunc: func() service.ObjectStorageService { return objects },
	}
	return srv
}

func TestBuildOCIRegistryHandler_NotServedWithoutBuilder(t *testing.T) {
	withOCIRegistryBuilder(t, nil)
	h, err := ociRegistryTestServer(t, &mocks.MockObjectStorageService{}, "quicbaas.test", false).buildOCIRegistryHandler()
	require.NoError(t, err)
	require.Nil(t, h)
}

func TestBuildOCIRegistryHandler_NotServedWithoutObjectStorageOrTrustDomain(t *testing.T) {
	var calls []ociBuilderCall
	withOCIRegistryBuilder(t, recordingOCIBuilder(&calls))
	h, err := ociRegistryTestServer(t, nil, "quicbaas.test", false).buildOCIRegistryHandler()
	require.NoError(t, err)
	require.Nil(t, h)
	h, err = ociRegistryTestServer(t, &mocks.MockObjectStorageService{}, "", false).buildOCIRegistryHandler()
	require.NoError(t, err)
	require.Nil(t, h)
	require.Empty(t, calls)
}

func TestBuildOCIRegistryHandler_ComposesFromNodeConfig(t *testing.T) {
	var calls []ociBuilderCall
	withOCIRegistryBuilder(t, recordingOCIBuilder(&calls))
	objects := &mocks.MockObjectStorageService{}
	for _, allow := range []bool{false, true} {
		h, err := ociRegistryTestServer(t, objects, "quicbaas.test", allow).buildOCIRegistryHandler()
		require.NoError(t, err)
		require.NotNil(t, h)
	}
	require.Equal(t, []ociBuilderCall{
		{objects, "quicbaas.test", false},
		{objects, "quicbaas.test", true},
	}, calls)

	var cfg config.OCIRegistryConfig
	require.False(t, cfg.AllowUnattested, "attestation is required by default")
}

func TestBuildOCIRegistryHandler_BuildErrorIsReturned(t *testing.T) {
	withOCIRegistryBuilder(t, func(service.ObjectStorageService, string, bool) (http.Handler, error) {
		return nil, errors.New("boom")
	})
	h, err := ociRegistryTestServer(t, &mocks.MockObjectStorageService{}, "quicbaas.test", false).buildOCIRegistryHandler()
	require.Error(t, err)
	require.Nil(t, h)
}
