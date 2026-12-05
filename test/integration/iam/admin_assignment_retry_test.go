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

// This file carries no build tag: the retry rule the admin integration tests
// rely on is pinned by a unit test that needs no cluster.

package iam_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// isLeaderNotAvailable reports whether a response is the server's retryable
// leader-election answer: a 503 whose JSON body has code leader_not_available
// and "retryable": true. Any other 503 (a timeout carries no code, a terminal
// leader loss answers retryable false or omits it) may follow a write that
// persisted.
func isLeaderNotAvailable(status int, body []byte) bool {
	if status != http.StatusServiceUnavailable {
		return false
	}
	var envelope struct {
		Code      string `json:"code"`
		Retryable bool   `json:"retryable"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return false
	}
	return envelope.Code == "leader_not_available" && envelope.Retryable
}

// postWithLeaderRetry POSTs body as JSON to url and replays the identical
// request, after wait, only while the answer is leader_not_available, at most
// retries times. It returns the last response's status and body and the
// number of requests sent; err is a transport or read failure.
func postWithLeaderRetry(client *http.Client, url string, body []byte, retries int, wait func()) (status int, respBody []byte, attempts int, err error) {
	for {
		if attempts > 0 {
			wait()
		}
		attempts++
		resp, err := client.Post(url, "application/json", bytes.NewReader(body))
		if err != nil {
			return 0, nil, attempts, err
		}
		respBody, err = io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return resp.StatusCode, nil, attempts, err
		}
		status = resp.StatusCode
		if !isLeaderNotAvailable(status, respBody) || attempts > retries {
			return status, respBody, attempts, nil
		}
	}
}

// scriptedRequest is what scriptedTransport saw of one request.
type scriptedRequest struct {
	method, url, body string
}

// scriptedTransport answers requests with queued responses, in order, and
// records every request; once the queue holds one response it repeats it.
type scriptedTransport struct {
	responses []scriptedResponse
	requests  []scriptedRequest
}

type scriptedResponse struct {
	status int
	body   string
}

func (s *scriptedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	s.requests = append(s.requests, scriptedRequest{method: req.Method, url: req.URL.String(), body: string(body)})
	next := s.responses[0]
	if len(s.responses) > 1 {
		s.responses = s.responses[1:]
	}
	return &http.Response{
		StatusCode: next.status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(next.body)),
		Request:    req,
	}, nil
}

func TestPostWithLeaderRetry(t *testing.T) {
	const (
		url         = "http://cluster.test/api/v1/admin/assignments"
		leaderLoss  = `{"code":"leader_not_available","message":"leader_not_available: the server could not complete the request","retryable":true}`
		timeout     = `{"error":"request timeout after 30s","retryable":true}`
		created     = `{"id":"a1"}`
		retries     = 3
		requestBody = `{"user_id":"u1","admin_role":"super_admin"}`
	)

	run := func(t *testing.T, responses ...scriptedResponse) (*scriptedTransport, int, []byte, int, int) {
		t.Helper()
		transport := &scriptedTransport{responses: responses}
		waits := 0
		status, body, attempts, err := postWithLeaderRetry(&http.Client{Transport: transport}, url, []byte(requestBody), retries, func() { waits++ })
		require.NoError(t, err)
		require.Len(t, transport.requests, attempts, "attempts counts every request sent")
		return transport, status, body, attempts, waits
	}

	t.Run("leader_loss_then_created_replays_the_same_request", func(t *testing.T) {
		transport, status, body, attempts, waits := run(t,
			scriptedResponse{http.StatusServiceUnavailable, leaderLoss},
			scriptedResponse{http.StatusCreated, created})
		assert.Equal(t, 2, attempts)
		assert.Equal(t, 1, waits)
		assert.Equal(t, http.StatusCreated, status)
		assert.JSONEq(t, created, string(body))
		for _, req := range transport.requests {
			assert.Equal(t, http.MethodPost, req.method)
			assert.Equal(t, url, req.url)
			assert.Equal(t, requestBody, req.body)
		}
	})

	t.Run("timeout_503_is_never_replayed", func(t *testing.T) {
		_, status, body, attempts, waits := run(t, scriptedResponse{http.StatusServiceUnavailable, timeout})
		assert.Equal(t, 1, attempts)
		assert.Equal(t, 0, waits)
		assert.Equal(t, http.StatusServiceUnavailable, status)
		assert.JSONEq(t, timeout, string(body))
	})

	t.Run("persistent_leader_loss_stops_after_retries", func(t *testing.T) {
		_, status, body, attempts, waits := run(t, scriptedResponse{http.StatusServiceUnavailable, leaderLoss})
		assert.Equal(t, retries+1, attempts)
		assert.Equal(t, retries, waits)
		assert.Equal(t, http.StatusServiceUnavailable, status)
		assert.True(t, isLeaderNotAvailable(status, body))
	})

	t.Run("terminal_leader_not_available_is_never_replayed", func(t *testing.T) {
		const terminal = `{"code":"leader_not_available","retryable":false}`
		_, status, body, attempts, waits := run(t, scriptedResponse{http.StatusServiceUnavailable, terminal})
		assert.Equal(t, 1, attempts)
		assert.Equal(t, 0, waits)
		assert.Equal(t, http.StatusServiceUnavailable, status)
		assert.JSONEq(t, terminal, string(body))
	})

	t.Run("leader_not_available_without_retryable_is_never_replayed", func(t *testing.T) {
		const unmarked = `{"code":"leader_not_available"}`
		_, status, body, attempts, waits := run(t, scriptedResponse{http.StatusServiceUnavailable, unmarked})
		assert.Equal(t, 1, attempts)
		assert.Equal(t, 0, waits)
		assert.Equal(t, http.StatusServiceUnavailable, status)
		assert.JSONEq(t, unmarked, string(body))
	})
}
