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

package helpers

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type leaderRetryRequest struct {
	method, url, body string
}

type leaderRetryResponse struct {
	status int
	body   string
}

// leaderRetryTransport answers with its scripted responses in order and
// repeats the last one once they run out, recording every request.
type leaderRetryTransport struct {
	responses []leaderRetryResponse
	requests  []leaderRetryRequest
}

func (s *leaderRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
	}
	s.requests = append(s.requests, leaderRetryRequest{req.Method, req.URL.String(), string(body)})
	i := len(s.requests) - 1
	if i >= len(s.responses) {
		i = len(s.responses) - 1
	}
	r := s.responses[i]
	return &http.Response{
		StatusCode: r.status,
		Body:       io.NopCloser(strings.NewReader(r.body)),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

func TestDoWithLeaderRetry(t *testing.T) {
	const (
		url         = "http://cluster.test/api/v1/parameters/a/b"
		leaderLoss  = `{"code":"leader_not_available","message":"leader_not_available: the server could not complete the request","retryable":true}`
		timeout     = `{"error":"request timeout after 30s","retryable":true}`
		created     = `{"path":"/a/b","created":true}`
		retries     = 3
		requestBody = `{"value":"dmFsdWU=","type":"string"}`
	)

	run := func(t *testing.T, responses ...leaderRetryResponse) (*leaderRetryTransport, int, []byte, int, int) {
		t.Helper()
		transport := &leaderRetryTransport{responses: responses}
		waits := 0
		status, body, attempts, err := DoWithLeaderRetry(&http.Client{Transport: transport}, func() (*http.Request, error) {
			req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader([]byte(requestBody)))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			return req, nil
		}, retries, func() { waits++ })
		require.NoError(t, err)
		require.Len(t, transport.requests, attempts, "attempts counts every request sent")
		return transport, status, body, attempts, waits
	}

	t.Run("leader_loss_then_ok_resends_the_same_request", func(t *testing.T) {
		transport, status, body, attempts, waits := run(t,
			leaderRetryResponse{http.StatusServiceUnavailable, leaderLoss},
			leaderRetryResponse{http.StatusOK, created})
		assert.Equal(t, 2, attempts)
		assert.Equal(t, 1, waits)
		assert.Equal(t, http.StatusOK, status)
		assert.JSONEq(t, created, string(body))
		for _, req := range transport.requests {
			assert.Equal(t, http.MethodPut, req.method)
			assert.Equal(t, url, req.url)
			assert.Equal(t, requestBody, req.body)
		}
	})

	t.Run("other_503_is_not_retried", func(t *testing.T) {
		_, status, body, attempts, waits := run(t, leaderRetryResponse{http.StatusServiceUnavailable, timeout})
		assert.Equal(t, 1, attempts)
		assert.Equal(t, 0, waits)
		assert.Equal(t, http.StatusServiceUnavailable, status)
		assert.JSONEq(t, timeout, string(body))
	})

	t.Run("persistent_leader_loss_stops_after_retries", func(t *testing.T) {
		_, status, body, attempts, waits := run(t, leaderRetryResponse{http.StatusServiceUnavailable, leaderLoss})
		assert.Equal(t, retries+1, attempts)
		assert.Equal(t, retries, waits)
		assert.Equal(t, http.StatusServiceUnavailable, status)
		assert.True(t, IsLeaderNotAvailable(status, body))
	})

	t.Run("leader_not_available_code_on_other_status_is_not_retried", func(t *testing.T) {
		_, status, _, attempts, waits := run(t, leaderRetryResponse{http.StatusInternalServerError, leaderLoss})
		assert.Equal(t, 1, attempts)
		assert.Equal(t, 0, waits)
		assert.Equal(t, http.StatusInternalServerError, status)
	})
}
