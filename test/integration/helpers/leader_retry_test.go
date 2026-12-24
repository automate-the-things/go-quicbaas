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
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

// authLeaderUnknown is the auth path's answer while a qrdb shard has no leader.
const authLeaderUnknown = `{"error":"auth/middleware: user store unavailable: tenant: get: service: not leader for shard 1, leader unknown"}`

func TestIsLeaderNotAvailable(t *testing.T) {
	assert.True(t, IsLeaderNotAvailable(http.StatusServiceUnavailable, []byte(authLeaderUnknown)))
	assert.True(t, IsLeaderNotAvailable(http.StatusServiceUnavailable, []byte(`{"error":"leader_not_available: x","code":"leader_not_available"}`)))
	assert.False(t, IsLeaderNotAvailable(http.StatusServiceUnavailable, []byte(`{"error":"request timeout after 30s","retryable":true}`)))
	assert.False(t, IsLeaderNotAvailable(http.StatusUnauthorized, []byte(authLeaderUnknown)))
	assert.False(t, IsLeaderNotAvailable(http.StatusForbidden, []byte(authLeaderUnknown)))
	assert.False(t, IsLeaderNotAvailable(http.StatusServiceUnavailable, []byte("not leader for shard 1, leader unknown")))
}

func TestLeaderRetryTransport(t *testing.T) {
	const (
		url         = "http://cluster.test/api/v1/secrets/a"
		timeout     = `{"error":"request timeout after 30s","retryable":true}`
		created     = `{"path":"/a","created":true}`
		retries     = 3
		requestBody = `{"value":"dmFsdWU="}`
	)

	run := func(t *testing.T, responses ...leaderRetryResponse) (*leaderRetryTransport, int, string) {
		t.Helper()
		base := &leaderRetryTransport{responses: responses}
		client := &http.Client{Transport: &LeaderRetryTransport{Base: base, Retries: retries, Wait: 0}}
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(requestBody))
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		for _, r := range base.requests {
			assert.Equal(t, http.MethodPost, r.method)
			assert.Equal(t, url, r.url)
			assert.Equal(t, requestBody, r.body)
		}
		return base, resp.StatusCode, string(body)
	}

	t.Run("auth_leader_unknown_twice_then_ok", func(t *testing.T) {
		base, status, body := run(t,
			leaderRetryResponse{http.StatusServiceUnavailable, authLeaderUnknown},
			leaderRetryResponse{http.StatusServiceUnavailable, authLeaderUnknown},
			leaderRetryResponse{http.StatusOK, created})
		assert.Len(t, base.requests, 3)
		assert.Equal(t, http.StatusOK, status)
		assert.JSONEq(t, created, body)
	})

	t.Run("other_503_is_not_retried", func(t *testing.T) {
		base, status, body := run(t, leaderRetryResponse{http.StatusServiceUnavailable, timeout})
		assert.Len(t, base.requests, 1)
		assert.Equal(t, http.StatusServiceUnavailable, status)
		assert.JSONEq(t, timeout, body)
	})

	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(code)+"_is_not_retried", func(t *testing.T) {
			base, status, body := run(t, leaderRetryResponse{code, authLeaderUnknown})
			assert.Len(t, base.requests, 1)
			assert.Equal(t, code, status)
			assert.JSONEq(t, authLeaderUnknown, body)
		})
	}

	t.Run("persistent_leader_unknown_stops_after_retries", func(t *testing.T) {
		base, status, body := run(t, leaderRetryResponse{http.StatusServiceUnavailable, authLeaderUnknown})
		assert.Len(t, base.requests, retries+1)
		assert.Equal(t, http.StatusServiceUnavailable, status)
		assert.JSONEq(t, authLeaderUnknown, body)
	})
}

func TestIsGRPCLeaderNotAvailable(t *testing.T) {
	const authText = "auth/middleware: user store unavailable: tenant: get: service: not leader for shard 1, leader unknown"
	assert.True(t, IsGRPCLeaderNotAvailable(status.Error(codes.Unavailable, authText)))
	assert.True(t, IsGRPCLeaderNotAvailable(status.Error(codes.Unavailable, "leader_not_available: retry")))
	assert.False(t, IsGRPCLeaderNotAvailable(status.Error(codes.Unavailable, "connection error: connection refused")))
	assert.False(t, IsGRPCLeaderNotAvailable(status.Error(codes.Unauthenticated, authText)))
	assert.False(t, IsGRPCLeaderNotAvailable(status.Error(codes.PermissionDenied, authText)))
	assert.False(t, IsGRPCLeaderNotAvailable(errors.New(authText)))
	assert.False(t, IsGRPCLeaderNotAvailable(nil))
}

func TestLeaderRetryUnaryInterceptor(t *testing.T) {
	const authText = "auth/middleware: user store unavailable: tenant: get: service: not leader for shard 1, leader unknown"
	const retries = 3
	run := func(errs ...error) (int, error) {
		calls := 0
		invoker := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
			i := calls
			calls++
			if i >= len(errs) {
				i = len(errs) - 1
			}
			return errs[i]
		}
		err := leaderRetryUnaryInterceptor(retries, 0)(context.Background(), "/svc/Method", "req", nil, nil, invoker)
		return calls, err
	}

	leader := status.Error(codes.Unavailable, authText)
	calls, err := run(leader, leader, nil)
	assert.Equal(t, 3, calls)
	assert.NoError(t, err)

	calls, err = run(leader)
	assert.Equal(t, retries+1, calls)
	assert.Equal(t, codes.Unavailable, status.Code(err))

	for _, other := range []error{
		status.Error(codes.Unavailable, "connection error: connection refused"),
		status.Error(codes.Unauthenticated, authText),
		status.Error(codes.PermissionDenied, authText),
	} {
		calls, err = run(other, nil)
		assert.Equal(t, 1, calls)
		assert.Equal(t, other, err)
	}
}

// fakeClientStream records what is sent and answers RecvMsg with recvErr.
type fakeClientStream struct {
	grpc.ClientStream
	sendErr error
	recvErr error
	sent    []any
	closed  bool
}

func (f *fakeClientStream) SendMsg(m any) error {
	f.sent = append(f.sent, m)
	return f.sendErr
}

func (f *fakeClientStream) RecvMsg(any) error { return f.recvErr }

func (f *fakeClientStream) CloseSend() error {
	f.closed = true
	return nil
}

func TestLeaderRetryStreamInterceptor(t *testing.T) {
	const authText = "auth/middleware: user store unavailable: tenant: get: service: not leader for shard 1, leader unknown"
	desc := &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}

	open := func(t *testing.T, streams ...*fakeClientStream) (grpc.ClientStream, *int) {
		t.Helper()
		opened := 0
		streamer := func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			s := streams[opened]
			opened++
			return s, nil
		}
		cs, err := leaderRetryStreamInterceptor(3, 0)(context.Background(), desc, nil, "/svc/Stream", streamer)
		require.NoError(t, err)
		return cs, &opened
	}

	t.Run("leader_unknown_reopens_and_replays", func(t *testing.T) {
		first := &fakeClientStream{recvErr: status.Error(codes.Unavailable, authText)}
		second := &fakeClientStream{}
		cs, opened := open(t, first, second)
		require.NoError(t, cs.SendMsg("header"))
		require.NoError(t, cs.RecvMsg(new(string)))
		assert.Equal(t, 2, *opened)
		assert.Equal(t, []any{"header"}, first.sent)
		assert.Equal(t, []any{"header"}, second.sent)

		// After the first receive nothing is recorded or replayed.
		require.NoError(t, cs.SendMsg("chunk"))
		require.NoError(t, cs.RecvMsg(new(string)))
		assert.Equal(t, 2, *opened)
		assert.Equal(t, []any{"header", "chunk"}, second.sent)
	})

	t.Run("send_eof_then_leader_unknown_replays_after_close", func(t *testing.T) {
		first := &fakeClientStream{sendErr: io.EOF, recvErr: status.Error(codes.Unavailable, authText)}
		second := &fakeClientStream{}
		cs, opened := open(t, first, second)
		require.NoError(t, cs.SendMsg("header"))
		require.NoError(t, cs.SendMsg("chunk"))
		require.NoError(t, cs.CloseSend())
		require.NoError(t, cs.RecvMsg(new(string)))
		assert.Equal(t, 2, *opened)
		assert.Equal(t, []any{"header", "chunk"}, second.sent)
		assert.True(t, second.closed)
	})

	t.Run("other_error_is_returned_unchanged", func(t *testing.T) {
		other := status.Error(codes.InvalidArgument, "bad chunk")
		first := &fakeClientStream{recvErr: other}
		cs, opened := open(t, first)
		require.NoError(t, cs.SendMsg("header"))
		assert.Equal(t, other, cs.RecvMsg(new(string)))
		assert.Equal(t, 1, *opened)
	})
}
