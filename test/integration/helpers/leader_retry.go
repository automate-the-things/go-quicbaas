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
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Defaults for the shared clients' leader-election retry: a qrdb shard
// election settles well within LeaderRetries x LeaderRetryWait.
const (
	LeaderRetries   = 20
	LeaderRetryWait = 500 * time.Millisecond
)

// leaderElectionMarkers are the texts of the auth path's answer while a qrdb
// shard has no leader ("... not leader for shard N, leader unknown").
var leaderElectionMarkers = []string{"not leader for shard", "leader unknown"}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// IsLeaderNotAvailable reports whether a response is the server's retryable
// answer to a qrdb leader election: a 503 whose JSON body carries the code
// leader_not_available, or the auth path's store-unavailable answer
// ({"error":"auth/middleware: user store unavailable: ... not leader for
// shard N, leader unknown"}), which carries no code. Any other 503 is not.
func IsLeaderNotAvailable(status int, body []byte) bool {
	if status != http.StatusServiceUnavailable {
		return false
	}
	var envelope struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return false
	}
	if envelope.Code == "leader_not_available" {
		return true
	}
	return containsAny(envelope.Error, leaderElectionMarkers...)
}

// IsGRPCLeaderNotAvailable reports whether err is the gRPC form of the same
// answer: codes.Unavailable whose message names the leader election. A
// transport Unavailable (connection refused and the like) and every other
// code are not.
func IsGRPCLeaderNotAvailable(err error) bool {
	if err == nil {
		return false
	}
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.Unavailable {
		return false
	}
	return containsAny(st.Message(), "not leader for shard", "leader unknown", "leader_not_available")
}

// waitForLeader sleeps d or until ctx is done, returning ctx's error then.
func waitForLeader(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// retryLogKey carries, in a context, where the retry loops report each
// retried attempt.
type retryLogKey struct{}

// withRetryLog returns ctx carrying logf, which retryUnavailable calls once
// for each 503 it retries and LeaderRetryTransport once for each
// leader-election 503 it resends, so a slow tenant setup names the call that
// got the 503 and the server's reason. A test passes t.Logf.
func withRetryLog(ctx context.Context, logf func(format string, args ...any)) context.Context {
	return context.WithValue(ctx, retryLogKey{}, logf)
}

// retryLogf returns the logger withRetryLog put in ctx, or nil.
func retryLogf(ctx context.Context) func(format string, args ...any) {
	logf, _ := ctx.Value(retryLogKey{}).(func(format string, args ...any))
	return logf
}

// LeaderRetryTransport resends a request, at most Retries times with Wait
// between attempts, while the answer is IsLeaderNotAvailable. Every other
// answer, and the last one once the retries run out, is returned with its
// status, headers and body as they stand. Each resend is reported through
// the logger withRetryLog put in the request's context, so a caller's retry
// log shows the POSTs this transport made below its own retry loop. A request whose body cannot be
// rebuilt (no GetBody) is never resent.
type LeaderRetryTransport struct {
	Base    http.RoundTripper
	Retries int
	Wait    time.Duration
}

// NewLeaderRetryTransport wraps base with the default retry bounds.
func NewLeaderRetryTransport(base http.RoundTripper) *LeaderRetryTransport {
	return &LeaderRetryTransport{Base: base, Retries: LeaderRetries, Wait: LeaderRetryWait}
}

// RoundTrip implements http.RoundTripper.
func (t *LeaderRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	canResend := req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
	attempt := req
	for i := 0; ; i++ {
		resp, err := base.RoundTrip(attempt)
		if err != nil {
			return resp, err
		}
		if resp.StatusCode != http.StatusServiceUnavailable {
			return resp, nil
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		if i >= t.Retries || !canResend || !IsLeaderNotAvailable(resp.StatusCode, body) {
			return resp, nil
		}
		if logf := retryLogf(req.Context()); logf != nil {
			logf("%s %s: leader retry %d got %d, retrying in %s: %s",
				req.Method, req.URL.Path, i+1, resp.StatusCode, t.Wait, strings.TrimSpace(string(body)))
		}
		if waitForLeader(req.Context(), t.Wait) != nil {
			return resp, nil
		}
		next := req.Clone(req.Context())
		if req.GetBody != nil {
			b, err := req.GetBody()
			if err != nil {
				return resp, nil
			}
			next.Body = b
		}
		attempt = next
	}
}

// LeaderRetryUnaryInterceptor retries a unary call while it fails with
// IsGRPCLeaderNotAvailable, with the default bounds.
func LeaderRetryUnaryInterceptor() grpc.UnaryClientInterceptor {
	return leaderRetryUnaryInterceptor(LeaderRetries, LeaderRetryWait)
}

func leaderRetryUnaryInterceptor(retries int, wait time.Duration) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		for i := 0; ; i++ {
			err := invoker(ctx, method, req, reply, cc, opts...)
			if err == nil || i >= retries || !IsGRPCLeaderNotAvailable(err) {
				return err
			}
			if waitForLeader(ctx, wait) != nil {
				return err
			}
		}
	}
}

// LeaderRetryStreamInterceptor reopens a stream that fails with
// IsGRPCLeaderNotAvailable before its first message is received, replaying
// the messages sent so far, with the default bounds.
func LeaderRetryStreamInterceptor() grpc.StreamClientInterceptor {
	return leaderRetryStreamInterceptor(LeaderRetries, LeaderRetryWait)
}

func leaderRetryStreamInterceptor(retries int, wait time.Duration) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		open := func() (grpc.ClientStream, error) {
			return streamer(ctx, desc, cc, method, opts...)
		}
		var cs grpc.ClientStream
		var err error
		for i := 0; ; i++ {
			cs, err = open()
			if err == nil || i >= retries || !IsGRPCLeaderNotAvailable(err) || waitForLeader(ctx, wait) != nil {
				break
			}
		}
		if err != nil {
			return nil, err
		}
		return &leaderRetryClientStream{ctx: ctx, open: open, retries: retries, wait: wait, cur: cs, recording: true}, nil
	}
}

// leaderRetryClientStream records what is sent until the first message is
// received, so that a stream the leader election fails can be reopened and
// replayed. mu guards the fields below it and is never held across a
// blocking stream call.
type leaderRetryClientStream struct {
	ctx     context.Context
	open    func() (grpc.ClientStream, error)
	retries int
	wait    time.Duration

	mu         sync.Mutex
	cur        grpc.ClientStream
	recording  bool
	sent       []any
	closedSend bool
}

func (s *leaderRetryClientStream) current() grpc.ClientStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

func (s *leaderRetryClientStream) Header() (metadata.MD, error) {
	return s.current().Header()
}

func (s *leaderRetryClientStream) Trailer() metadata.MD {
	return s.current().Trailer()
}

func (s *leaderRetryClientStream) Context() context.Context {
	return s.current().Context()
}

func (s *leaderRetryClientStream) CloseSend() error {
	s.mu.Lock()
	s.closedSend = true
	cs := s.cur
	s.mu.Unlock()
	return cs.CloseSend()
}

func (s *leaderRetryClientStream) SendMsg(m any) error {
	s.mu.Lock()
	cs, rec := s.cur, s.recording
	if rec {
		kept := m
		if pm, ok := m.(proto.Message); ok {
			kept = proto.Clone(pm)
		}
		s.sent = append(s.sent, kept)
	}
	s.mu.Unlock()
	err := cs.SendMsg(m)
	if errors.Is(err, io.EOF) && rec {
		// The stream ended; the next RecvMsg reports its status and, if it
		// is the leader election, replays this message on a new stream.
		return nil
	}
	return err
}

func (s *leaderRetryClientStream) RecvMsg(m any) error {
	s.mu.Lock()
	cs, rec := s.cur, s.recording
	s.mu.Unlock()
	err := cs.RecvMsg(m)
	for attempt := 0; err != nil && rec && attempt < s.retries && IsGRPCLeaderNotAvailable(err); attempt++ {
		if waitForLeader(s.ctx, s.wait) != nil {
			return err
		}
		var next grpc.ClientStream
		if next, err = s.reopen(); err != nil {
			continue
		}
		err = next.RecvMsg(m)
	}
	if err == nil && rec {
		s.mu.Lock()
		s.recording = false
		s.sent = nil
		s.mu.Unlock()
	}
	return err
}

// reopen opens a new stream, makes it current and replays the recorded
// messages (and CloseSend) on it.
func (s *leaderRetryClientStream) reopen() (grpc.ClientStream, error) {
	next, err := s.open()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cur = next
	sent := append([]any(nil), s.sent...)
	closedSend := s.closedSend
	s.mu.Unlock()
	for _, m := range sent {
		if err := next.SendMsg(m); err != nil {
			if errors.Is(err, io.EOF) {
				// The next RecvMsg reports the stream's status.
				return next, nil
			}
			return nil, err
		}
	}
	if closedSend {
		if err := next.CloseSend(); err != nil {
			return nil, err
		}
	}
	return next, nil
}

// LeaderRetryDialOptions installs both leader-election interceptors.
func LeaderRetryDialOptions() []grpc.DialOption {
	return []grpc.DialOption{
		grpc.WithChainUnaryInterceptor(LeaderRetryUnaryInterceptor()),
		grpc.WithChainStreamInterceptor(LeaderRetryStreamInterceptor()),
	}
}

// DoWithLeaderRetry sends the request newReq builds and, while the answer is
// leader_not_available, calls wait and sends a freshly built request again,
// at most retries times. It returns the last answer's status and body and
// the number of requests sent. A transport or build error returns at once.
func DoWithLeaderRetry(client *http.Client, newReq func() (*http.Request, error), retries int, wait func()) (status int, body []byte, attempts int, err error) {
	for {
		req, err := newReq()
		if err != nil {
			return 0, nil, attempts, err
		}
		attempts++
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, attempts, err
		}
		body, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return resp.StatusCode, nil, attempts, err
		}
		status = resp.StatusCode
		if attempts > retries || !IsLeaderNotAvailable(status, body) {
			return status, body, attempts, nil
		}
		wait()
	}
}
