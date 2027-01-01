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

//go:build awss3

package backup

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestNewStorageBackend_S3Endpoint proves an S3-compatible server is reached by
// the s3 provider: NewStorageBackend builds it from a bare endpoint.
func TestNewStorageBackend_S3Endpoint(t *testing.T) {
	backend, err := NewStorageBackend(&Config{
		StorageBackend: "s3",
		StorageConfig: map[string]string{
			"endpoint":       "127.0.0.1:1",
			"bucket":         "backups",
			"region":         "us-east-1",
			"access_key":     "test",
			"secret_key":     "test",
			"use_ssl":        "false",
			"use_path_style": "true",
		},
	})
	require.NoError(t, err)
	require.NotNil(t, backend)
}

// TestS3EndpointStorage_PutOverPlainHTTPWithUseSSLFalse proves use_ssl=false is
// honoured for a bare endpoint: the Put reaches a plain-HTTP server, with
// path-style addressing and signed for the configured key and region.
func TestS3EndpointStorage_PutOverPlainHTTPWithUseSSLFalse(t *testing.T) {
	var (
		mu     sync.Mutex
		seen   []string
		signed []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		signed = append(signed, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	backend, err := NewStorageBackend(&Config{
		StorageBackend: "s3",
		StorageConfig: map[string]string{
			"endpoint":       strings.TrimPrefix(srv.URL, "http://"),
			"bucket":         "backups",
			"region":         "eu-west-1",
			"access_key":     "endpoint-key",
			"secret_key":     "test",
			"use_ssl":        "false",
			"use_path_style": "true",
		},
	})
	require.NoError(t, err)

	require.NoError(t, backend.PutWithContext(context.Background(), "k", bytes.NewReader([]byte("x"))))

	mu.Lock()
	defer mu.Unlock()
	require.Contains(t, seen, "PUT /backups/k")
	require.Contains(t, strings.Join(signed, "\n"), "Credential=endpoint-key/")
	require.Contains(t, strings.Join(signed, "\n"), "/eu-west-1/s3/aws4_request")
}

// TestS3EndpointStorage_BareEndpointWithoutUseSSLStaysHTTPS proves a bare
// endpoint without use_ssl is dialled over HTTPS, as the storage library does
// on its own: the plain-HTTP server never serves the object.
func TestS3EndpointStorage_BareEndpointWithoutUseSSLStaysHTTPS(t *testing.T) {
	var (
		mu   sync.Mutex
		seen []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	backend, err := NewStorageBackend(&Config{
		StorageBackend: "s3",
		StorageConfig: map[string]string{
			"endpoint":       strings.TrimPrefix(srv.URL, "http://"),
			"bucket":         "backups",
			"region":         "us-east-1",
			"access_key":     "test",
			"secret_key":     "test",
			"use_path_style": "true",
		},
	})
	require.NoError(t, err)

	require.Error(t, backend.PutWithContext(context.Background(), "k", bytes.NewReader([]byte("x"))))

	mu.Lock()
	defer mu.Unlock()
	require.NotContains(t, seen, "PUT /backups/k")
}
