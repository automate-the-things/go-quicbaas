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

package main

import (
	"bytes"
	"context"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// dataCLIService is the embedded backend the data command tests run against.
// It records each request and answers with one entity.
type dataCLIService struct {
	*testutil.MockQuicBaaS
	queries []*service.QueryRequest
	lists   []*service.ListRequest
}

// Query records req and streams one match.
func (s *dataCLIService) Query(_ context.Context, req *service.QueryRequest, stream chan<- *service.QueryResponse) error {
	defer close(stream)
	s.queries = append(s.queries, req)
	stream <- &service.QueryResponse{Entities: []*service.Entity{{ID: 7, Data: []byte(`{"email":"a@example.com"}`)}}}
	return nil
}

// List records req and streams an empty page.
func (s *dataCLIService) List(_ context.Context, req *service.ListRequest, stream chan<- *service.ListResponse) error {
	defer close(stream)
	s.lists = append(s.lists, req)
	stream <- &service.ListResponse{}
	return nil
}

// restoreDataFlags puts the data commands' flag variables back to their
// defaults when the test ends: registering the flags assigns the defaults.
func restoreDataFlags(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { _ = newDataCommands() })
}

// withDataCLI points the data commands at an embedded client over a
// recording service.
func withDataCLI(t *testing.T) *dataCLIService {
	t.Helper()
	svc := &dataCLIService{MockQuicBaaS: testutil.NewMockQuicBaaS()}
	client, err := quicbaas.NewClient("embedded", quicbaas.WithEmbedded(svc))
	require.NoError(t, err)

	origFactory, origTimeout := sdkClientFactory, globalTimeout
	sdkClientFactory = func() (quicbaas.Client, error) { return client, nil }
	globalTimeout = 5 * time.Second
	t.Cleanup(func() { sdkClientFactory, globalTimeout = origFactory, origTimeout })
	restoreDataFlags(t)
	return svc
}

// runData runs one data command with its flags parsed as from a shell.
func runData(args ...string) error {
	cmd := newDataCommands()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	return cmd.Execute()
}

// A query without --limit is answered on the embedded transport, which
// refuses a limit.
func TestDataQuery_PlainQuerySendsNoLimit(t *testing.T) {
	svc := withDataCLI(t)

	require.NoError(t, runData("query", "user", "--index", "email", "--value", "a@example.com"))

	require.Len(t, svc.queries, 1)
	assert.Equal(t, "user", svc.queries[0].EntityType)
	assert.Equal(t, "email", svc.queries[0].IndexName)
	assert.Equal(t, []byte("a@example.com"), svc.queries[0].Value)
}

// A limit the user gives is sent, and the refusal is returned.
func TestDataQuery_GivenLimitIsSentAndRefusalShown(t *testing.T) {
	svc := withDataCLI(t)

	var err error
	shown := captureStderr(t, func() {
		err = runData("query", "user", "--index", "email", "--value", "a@example.com", "--limit", "50")
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Limit")
	assert.Contains(t, shown, "Limit")
	assert.Empty(t, svc.queries)
}

// The list flags and the group's --consistency reach the request.
func TestDataList_FlagsReachTheRequest(t *testing.T) {
	svc := withDataCLI(t)

	require.NoError(t, runData("list", "user"))
	require.NoError(t, runData("list", "user", "--limit", "5", "--cursor", "next", "--consistency", "eventual"))

	require.Len(t, svc.lists, 2)
	assert.Equal(t, uint64(100), svc.lists[0].PageSize)
	assert.Empty(t, svc.lists[0].PageToken)
	assert.Equal(t, service.ConsistencyLevelLinearizable, svc.lists[0].Consistency)
	assert.Equal(t, uint64(5), svc.lists[1].PageSize)
	assert.Equal(t, "next", svc.lists[1].PageToken)
	assert.Equal(t, service.ConsistencyLevelEventual, svc.lists[1].Consistency)
}

// unavailableGRPC serves gRPC that answers every call with Unavailable and
// counts the calls. It points --tls-ca at the server's certificate.
func unavailableGRPC(t *testing.T, attempts *atomic.Int32) string {
	t.Helper()
	// The certificate of httptest names 127.0.0.1.
	certs := httptest.NewTLSServer(nil)
	t.Cleanup(certs.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certs.Certificate().Raw}), 0o600))
	origCA := tlsCA
	tlsCA = ca
	t.Cleanup(func() { tlsCA = origCA })

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer(
		grpc.Creds(credentials.NewServerTLSFromCert(&certs.TLS.Certificates[0])),
		grpc.UnknownServiceHandler(func(any, grpc.ServerStream) error {
			attempts.Add(1)
			return status.Error(codes.Unavailable, "unavailable")
		}))
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

// unavailableREST serves the daemon's query route only, answers it with 503
// and counts the requests. Any other path is answered 404, as by the daemon,
// and is not counted.
func unavailableREST(t *testing.T, attempts *atomic.Int32) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/query/{type}/{index}", func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// --max-retries bounds the attempts and --retry-backoff is the wait before
// the first retry, against a server that stays unavailable.
func TestDataCommands_RetryFlagsReachTheClient(t *testing.T) {
	tests := []struct {
		transport string
		serve     func(*testing.T, *atomic.Int32) string
		args      []string
	}{
		{"grpc", unavailableGRPC, []string{"get", "user", "7"}},
		{"rest", unavailableREST, []string{"query", "user", "--index", "email", "--value", "a@example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.transport, func(t *testing.T) {
			var attempts atomic.Int32
			origFactory, origTimeout := sdkClientFactory, globalTimeout
			origTransport, origAddress := transport, address
			t.Cleanup(func() {
				sdkClientFactory, globalTimeout = origFactory, origTimeout
				transport, address = origTransport, origAddress
			})
			restoreDataFlags(t)
			transport, address, globalTimeout = tt.transport, tt.serve(t, &attempts), 30*time.Second
			sdkClientFactory = createSDKClient
			run := func(flags ...string) error {
				attempts.Store(0)
				// Each CLI process builds its own client.
				resetSDKClient()
				defer func() { require.NoError(t, closeSDKClient()) }()
				return runData(append(append([]string{}, tt.args...), flags...)...)
			}

			require.Error(t, run("--max-retries", "1", "--retry-backoff", "1ms"))
			assert.Equal(t, int32(2), attempts.Load(), "one attempt and one retry")

			require.Error(t, run("--max-retries", "5", "--retry-backoff", "1ms"))
			assert.Equal(t, int32(6), attempts.Load(), "one attempt and five retries")

			const backoff = 700 * time.Millisecond // well over the 100ms default
			start := time.Now()
			require.Error(t, run("--max-retries", "1", "--retry-backoff", backoff.String()))
			assert.GreaterOrEqual(t, time.Since(start), backoff)

			err := run("--max-retries", "-1")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "maxRetries cannot be negative")
			assert.Zero(t, attempts.Load())
		})
	}
}
