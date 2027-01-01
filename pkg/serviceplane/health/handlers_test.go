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

package health

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// execFunc is an Execer made of a function.
type execFunc func(ctx context.Context, container string, command []string) (int, error)

func (f execFunc) Exec(ctx context.Context, container string, command []string) (int, error) {
	return f(ctx, container, command)
}

// closedAddress is a loopback address nothing listens on.
func closedAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, l.Close())
	return l.Addr().String()
}

// serve starts a server and returns its host:port.
func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestHTTPGetHandler(t *testing.T) {
	const body = "the-body-of-the-answer"

	t.Run("no proxy is used", func(t *testing.T) {
		// net/http never takes a proxy of the environment for a loopback
		// address, so the address here is a name that does not resolve. This
		// runs first: net/http reads the environment's proxy once.
		proxied := make(chan struct{}, 1)
		proxy := serve(t, func(http.ResponseWriter, *http.Request) { proxied <- struct{}{} })
		t.Setenv("HTTP_PROXY", "http://"+proxy)
		t.Setenv("http_proxy", "http://"+proxy)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		require.Error(t, (&HTTPGetHandler{Address: "probe.invalid:80", Path: "/"}).Check(ctx))
		assert.Empty(t, proxied)
	})

	for _, code := range []int{http.StatusOK, http.StatusNoContent, 399} {
		t.Run("succeeds on "+strconv.Itoa(code), func(t *testing.T) {
			addr := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
			assert.NoError(t, (&HTTPGetHandler{Address: addr, Path: "/"}).Check(t.Context()))
		})
	}

	t.Run("a redirect is success and is not followed", func(t *testing.T) {
		asked := make(chan string, 4)
		addr := serve(t, func(w http.ResponseWriter, r *http.Request) {
			asked <- r.URL.Path
			if r.URL.Path == "/from" {
				http.Redirect(w, r, "/target", http.StatusFound)
			}
		})
		require.NoError(t, (&HTTPGetHandler{Address: addr, Path: "/from"}).Check(t.Context()))
		require.Len(t, asked, 1, "the target of the redirect was asked")
		assert.Equal(t, "/from", <-asked)
	})

	for _, code := range []int{http.StatusBadRequest, http.StatusNotFound, http.StatusInternalServerError} {
		t.Run("fails on "+strconv.Itoa(code), func(t *testing.T) {
			addr := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
				_, _ = w.Write([]byte(body))
			})
			err := (&HTTPGetHandler{Address: addr, Path: "/"}).Check(t.Context())
			var status *HTTPStatusError
			require.ErrorAs(t, err, &status)
			assert.Equal(t, code, status.Code)
			assert.Contains(t, err.Error(), strconv.Itoa(code))
			assert.NotContains(t, err.Error(), body)
		})
	}

	t.Run("the server sees the path and its query", func(t *testing.T) {
		asked := make(chan string, 1)
		addr := serve(t, func(_ http.ResponseWriter, r *http.Request) { asked <- r.Method + " " + r.RequestURI })
		require.NoError(t, (&HTTPGetHandler{Address: addr, Path: "/healthz/live?full=1&x=a%20b"}).Check(t.Context()))
		assert.Equal(t, "GET /healthz/live?full=1&x=a%20b", <-asked)
	})

	t.Run("each run has a connection of its own", func(t *testing.T) {
		peers := make(chan string, 2)
		addr := serve(t, func(_ http.ResponseWriter, r *http.Request) { peers <- r.RemoteAddr })
		h := &HTTPGetHandler{Address: addr, Path: "/"}
		require.NoError(t, h.Check(t.Context()))
		require.NoError(t, h.Check(t.Context()))
		assert.NotEqual(t, <-peers, <-peers)
	})

	t.Run("a server that never answers fails at the deadline", func(t *testing.T) {
		release := make(chan struct{})
		addr := serve(t, func(http.ResponseWriter, *http.Request) { <-release })
		// Runs before the server's Close, which waits for the request.
		t.Cleanup(func() { close(release) })
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		assert.ErrorIs(t, (&HTTPGetHandler{Address: addr, Path: "/"}).Check(ctx), context.DeadlineExceeded)
	})

	t.Run("an ended context fails", func(t *testing.T) {
		addr := serve(t, func(http.ResponseWriter, *http.Request) {})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		assert.ErrorIs(t, (&HTTPGetHandler{Address: addr, Path: "/"}).Check(ctx), context.Canceled)
	})

	t.Run("a closed port fails", func(t *testing.T) {
		err := (&HTTPGetHandler{Address: closedAddress(t), Path: "/"}).Check(t.Context())
		require.Error(t, err)
		var status *HTTPStatusError
		assert.NotErrorAs(t, err, &status)
	})

	t.Run("a path that is no URL fails", func(t *testing.T) {
		assert.Error(t, (&HTTPGetHandler{Address: "127.0.0.1:80", Path: "/%zz"}).Check(t.Context()))
	})

	t.Run("no address", func(t *testing.T) {
		assert.ErrorIs(t, (&HTTPGetHandler{Path: "/"}).Check(t.Context()), ErrConfig)
	})
}

func TestTCPSocketHandler(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	h := &TCPSocketHandler{Address: l.Addr().String()}

	require.NoError(t, h.Check(t.Context()), "an open port")

	// The handler closed its side: the accepted connection reads its end.
	conn, err := l.Accept()
	require.NoError(t, err)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	n, err := conn.Read(make([]byte, 1))
	assert.Zero(t, n)
	require.Error(t, err)
	assert.NotErrorIs(t, err, os.ErrDeadlineExceeded, "the handler left its connection open")
	require.NoError(t, conn.Close())

	ended, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorIs(t, h.Check(ended), context.Canceled, "an ended context")

	late, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	assert.ErrorIs(t, h.Check(late), context.DeadlineExceeded, "a context past its deadline")

	require.NoError(t, l.Close())
	assert.Error(t, h.Check(t.Context()), "the port after its listener closed")

	assert.ErrorIs(t, (&TCPSocketHandler{}).Check(t.Context()), ErrConfig, "no address")
}

func TestExecHandler_ExitCodeAndTimeout(t *testing.T) {
	answer := func(code int, err error) Execer {
		return execFunc(func(context.Context, string, []string) (int, error) { return code, err })
	}

	t.Run("exit 0 succeeds", func(t *testing.T) {
		assert.NoError(t, (&ExecHandler{Execer: answer(0, nil)}).Check(t.Context()))
	})

	t.Run("another exit code fails with it", func(t *testing.T) {
		err := (&ExecHandler{Execer: answer(3, nil)}).Check(t.Context())
		var exit *ExitCodeError
		require.ErrorAs(t, err, &exit)
		assert.Equal(t, 3, exit.Code)
		assert.Contains(t, err.Error(), "3")
	})

	t.Run("an error of the Execer is wrapped", func(t *testing.T) {
		gone := errors.New("no such container")
		err := (&ExecHandler{Execer: answer(0, gone)}).Check(t.Context())
		require.ErrorIs(t, err, gone)
		var exit *ExitCodeError
		assert.NotErrorAs(t, err, &exit)
	})

	// What an Execer answers once its context has ended is not the command's
	// answer, whatever it is.
	killed := errors.New("signal: killed")
	for _, tc := range []struct {
		name string
		code int
		err  func(ctx context.Context) error
	}{
		{"the context's error", 0, func(ctx context.Context) error { return ctx.Err() }},
		{"an error of its own", 0, func(context.Context) error { return killed }},
		{"an exit code", 137, func(context.Context) error { return nil }},
		{"exit 0", 0, func(context.Context) error { return nil }},
	} {
		t.Run("an Execer that blocks until its context ends answers "+tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			err := (&ExecHandler{Execer: execFunc(func(ctx context.Context, _ string, _ []string) (int, error) {
				<-ctx.Done()
				return tc.code, tc.err(ctx)
			})}).Check(ctx)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			if own := tc.err(t.Context()); own != nil {
				assert.ErrorIs(t, err, own)
			}
		})
	}

	t.Run("the Execer receives the container and the command", func(t *testing.T) {
		var container string
		var command []string
		h := &ExecHandler{
			Execer: execFunc(func(_ context.Context, c string, cmd []string) (int, error) {
				container, command = c, cmd
				return 0, nil
			}),
			Container: "sidecar",
			Command:   []string{"/bin/check", "--deep", "a b"},
		}
		require.NoError(t, h.Check(t.Context()))
		assert.Equal(t, "sidecar", container)
		assert.Equal(t, []string{"/bin/check", "--deep", "a b"}, command)
	})

	t.Run("no Execer", func(t *testing.T) {
		assert.ErrorIs(t, (&ExecHandler{}).Check(t.Context()), ErrConfig)
	})
}

// TestNetworkError_SocketDeadline covers the socket that reaches the
// context's deadline before the context's own timer has fired.
func TestNetworkError_SocketDeadline(t *testing.T) {
	socket := &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}
	err := networkError(t.Context(), socket)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorIs(t, err, socket)

	refused := errors.New("refused")
	assert.Equal(t, refused, networkError(t.Context(), refused))
}
