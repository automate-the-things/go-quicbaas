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
	objects     service.ObjectStorageService
	trustDomain string
	settings    config.OCIRegistryConfig
}

func withOCIRegistryBuilder(t *testing.T, b OCIRegistryBuilder) {
	t.Helper()
	orig := newOCIRegistryHandler
	t.Cleanup(func() { SetOCIRegistryBuilder(orig) })
	SetOCIRegistryBuilder(b)
}

func recordingOCIBuilder(calls *[]ociBuilderCall) OCIRegistryBuilder {
	return func(objects service.ObjectStorageService, trustDomain string, settings config.OCIRegistryConfig) (http.Handler, error) {
		*calls = append(*calls, ociBuilderCall{objects, trustDomain, settings})
		return http.NotFoundHandler(), nil
	}
}

func ociRegistryTestServer(t *testing.T, objects service.ObjectStorageService, trustDomain string, settings config.OCIRegistryConfig) *Server {
	t.Helper()
	srv := newTestServer(t)
	srv.config = &config.Config{}
	srv.config.IAM.SPIFFETrustDomain = trustDomain
	srv.config.OCIRegistry = settings
	srv.quicBaaSService = &mocks.MockQuicBaaS{
		ObjectStorageServiceFunc: func() service.ObjectStorageService { return objects },
	}
	return srv
}

func TestBuildOCIRegistryHandler_NotServedWithoutBuilder(t *testing.T) {
	withOCIRegistryBuilder(t, nil)
	h, err := ociRegistryTestServer(t, &mocks.MockObjectStorageService{}, "quicbaas.test", config.OCIRegistryConfig{}).buildOCIRegistryHandler()
	require.NoError(t, err)
	require.Nil(t, h)
}

func TestBuildOCIRegistryHandler_NotServedWithoutObjectStorageOrTrustDomain(t *testing.T) {
	var calls []ociBuilderCall
	withOCIRegistryBuilder(t, recordingOCIBuilder(&calls))
	h, err := ociRegistryTestServer(t, nil, "quicbaas.test", config.OCIRegistryConfig{}).buildOCIRegistryHandler()
	require.NoError(t, err)
	require.Nil(t, h)
	h, err = ociRegistryTestServer(t, &mocks.MockObjectStorageService{}, "", config.OCIRegistryConfig{}).buildOCIRegistryHandler()
	require.NoError(t, err)
	require.Nil(t, h)
	require.Empty(t, calls)
}

func TestBuildOCIRegistryHandler_ComposesFromNodeConfig(t *testing.T) {
	var calls []ociBuilderCall
	withOCIRegistryBuilder(t, recordingOCIBuilder(&calls))
	objects := &mocks.MockObjectStorageService{}
	settings := []config.OCIRegistryConfig{
		{},
		{AllowUnattested: true},
		{RequireEncryptedLayers: true},
	}
	for _, s := range settings {
		h, err := ociRegistryTestServer(t, objects, "quicbaas.test", s).buildOCIRegistryHandler()
		require.NoError(t, err)
		require.NotNil(t, h)
	}
	require.Equal(t, []ociBuilderCall{
		{objects, "quicbaas.test", settings[0]},
		{objects, "quicbaas.test", settings[1]},
		{objects, "quicbaas.test", settings[2]},
	}, calls)

	var cfg config.OCIRegistryConfig
	require.False(t, cfg.AllowUnattested, "attestation is required by default")
	require.False(t, cfg.RequireEncryptedLayers, "unencrypted layers are accepted by default")
}

func TestBuildOCIRegistryHandler_BuildErrorIsReturned(t *testing.T) {
	withOCIRegistryBuilder(t, func(service.ObjectStorageService, string, config.OCIRegistryConfig) (http.Handler, error) {
		return nil, errors.New("boom")
	})
	h, err := ociRegistryTestServer(t, &mocks.MockObjectStorageService{}, "quicbaas.test", config.OCIRegistryConfig{}).buildOCIRegistryHandler()
	require.Error(t, err)
	require.Nil(t, h)
}
