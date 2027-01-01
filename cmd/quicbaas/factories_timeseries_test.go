//go:build timeseries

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
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTimeSeriesCommands_RetryFlagsReachTheGRPCClient runs a time-series
// command against a server that stays unavailable: --max-retries bounds the
// attempts and --retry-backoff is the wait before the first retry.
func TestTimeSeriesCommands_RetryFlagsReachTheGRPCClient(t *testing.T) {
	var attempts atomic.Int32
	origTransport, origAddress, origTimeout := transport, address, globalTimeout
	origRetries, origBackoff, origTokenFile := maxRetries, retryBackoff, authTokenFile
	origCert, origKey, origTLS, origOutput := tlsCert, tlsKey, tlsEnabled, outputFormat
	t.Cleanup(func() {
		transport, address, globalTimeout = origTransport, origAddress, origTimeout
		maxRetries, retryBackoff, authTokenFile = origRetries, origBackoff, origTokenFile
		tlsCert, tlsKey, tlsEnabled, outputFormat = origCert, origKey, origTLS, origOutput
	})
	transport, address, globalTimeout = "grpc", unavailableGRPC(t, &attempts), 30*time.Second
	authTokenFile = filepath.Join(t.TempDir(), "no-session.json")
	ca := tlsCA
	run := func(flags ...string) error {
		attempts.Store(0)
		cmd := newTimeSeriesCommands()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append([]string{"list-metrics", "--tls-ca", ca}, flags...))
		return cmd.Execute()
	}

	require.Error(t, run("--max-retries", "0", "--retry-backoff", "1ms"))
	assert.Equal(t, int32(1), attempts.Load(), "one attempt and no retry")

	require.Error(t, run("--max-retries", "5", "--retry-backoff", "1ms"))
	assert.Equal(t, int32(6), attempts.Load(), "one attempt and five retries")

	const backoff = 700 * time.Millisecond // well over the 100ms default
	start := time.Now()
	require.Error(t, run("--max-retries", "1", "--retry-backoff", backoff.String()))
	// The client varies each wait by up to 10% either way.
	assert.GreaterOrEqual(t, time.Since(start), backoff*9/10)

	require.Error(t, run("--max-retries", "-1"))
	assert.Zero(t, attempts.Load(), "a negative retry count is refused before any call")
}

func TestCreateTimeSeriesRESTClient(t *testing.T) {
	client, err := createTimeSeriesRESTClient()
	assert.Nil(t, client)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "REST transport is not yet implemented")
}

// TestCreateTimeSeriesClient_UnsupportedTransport verifies unsupported transport error.
func TestCreateTimeSeriesClient_UnsupportedTransport(t *testing.T) {
	// Save and restore the global transport variable
	originalTransport := transport
	defer func() { transport = originalTransport }()

	transport = "unsupported_protocol"
	client, err := createTimeSeriesClient()
	assert.Nil(t, client)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported transport")
}

// TestCreateTimeSeriesClient_QUICTransport verifies QUIC transport returns not-supported.
func TestCreateTimeSeriesClient_QUICTransport(t *testing.T) {
	originalTransport := transport
	defer func() { transport = originalTransport }()

	transport = "quic"
	client, err := createTimeSeriesClient()
	assert.Nil(t, client)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "QUIC transport is not yet supported")
}
