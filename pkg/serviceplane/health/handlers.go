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
	"fmt"
	"net"
	"net/http"
	"os"
)

// Handler is one check of a container.
type Handler interface {
	// Check runs the check once; nil is success. The context bounds the run:
	// when it ends, Check returns an error that errors.Is matches to the
	// context's error.
	Check(ctx context.Context) error
}

// Execer runs a command in a container of the instance.
type Execer interface {
	// Exec runs command, without a shell, in the container the manifest
	// names container, and answers its exit code. An error means that the
	// command could not be run; an exit code other than 0 is not an error.
	// Exec returns when the context ends. The error's text can reach a
	// report's reason, so it must not carry the command's output.
	Exec(ctx context.Context, container string, command []string) (exitCode int, err error)
}

// ExecHandler runs a command in a container; exit 0 is success.
type ExecHandler struct {
	// Execer runs the command.
	Execer Execer
	// Container is the container's name in the manifest.
	Container string
	// Command is the program and its arguments.
	Command []string
}

// Check runs the command once. An exit code other than 0 is an
// *ExitCodeError.
func (h *ExecHandler) Check(ctx context.Context) error {
	if h.Execer == nil {
		return fmt.Errorf("%w: exec: no Execer", ErrConfig)
	}
	code, err := h.Execer.Exec(ctx, h.Container, h.Command)
	// A command that the end of the context killed can still answer an exit
	// code. It is not the command's own answer.
	if ended := ctx.Err(); ended != nil {
		return fmt.Errorf("exec: %w", withContextError(ended, err))
	}
	if err != nil {
		return fmt.Errorf("exec: %w", err)
	}
	if code != 0 {
		return &ExitCodeError{Code: code}
	}
	return nil
}

// HTTPGetHandler asks a path over HTTP; a status from 200 to 399 is success.
type HTTPGetHandler struct {
	// Address is the host:port the request goes to.
	Address string
	// Path is the request's path, with its query if it has one; it begins
	// with /.
	Path string
}

// Check sends one GET request on a connection of its own. It uses no proxy,
// does not follow a redirect, since the 3xx answer is itself the success, and
// does not read the answer's body. A status outside 200 to 399 is an
// *HTTPStatusError.
func (h *HTTPGetHandler) Check(ctx context.Context) error {
	if h.Address == "" {
		return fmt.Errorf("%w: httpGet: no address", ErrConfig)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+h.Address+h.Path, http.NoBody)
	if err != nil {
		return fmt.Errorf("httpGet: %w", err)
	}
	client := http.Client{
		Transport: &http.Transport{
			Proxy:             nil,
			DisableKeepAlives: true,
			// A transport detaches a dial from its request, so that a later
			// request can use the connection. No later request comes here:
			// the dial ends with the run.
			DialContext: func(_ context.Context, network, address string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, network, address)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("httpGet: %w", networkError(ctx, err))
	}
	// The status is the answer; an error of closing an unread body says
	// nothing about it.
	_ = resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusBadRequest {
		return &HTTPStatusError{Code: resp.StatusCode}
	}
	return nil
}

// TCPSocketHandler opens a TCP connection; an accepted connection is success.
type TCPSocketHandler struct {
	// Address is the host:port the connection goes to.
	Address string
}

// Check opens one connection and closes it at once.
func (h *TCPSocketHandler) Check(ctx context.Context) error {
	if h.Address == "" {
		return fmt.Errorf("%w: tcpSocket: no address", ErrConfig)
	}
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", h.Address)
	if err != nil {
		return fmt.Errorf("tcpSocket: %w", networkError(ctx, err))
	}
	// The connection was accepted, which is the success.
	_ = conn.Close()
	return nil
}

// networkError is err, a failure of a dial or a request bounded by ctx only,
// made to match the context's error when the end of the context caused it. The
// socket holds the context's deadline as well and can reach it first, so a
// socket deadline is the context's deadline even while ctx.Err is still nil.
func networkError(ctx context.Context, err error) error {
	ended := ctx.Err()
	if ended == nil && errors.Is(err, os.ErrDeadlineExceeded) {
		ended = context.DeadlineExceeded
	}
	if ended == nil {
		return err
	}
	return withContextError(ended, err)
}

// withContextError is err made to match ended, the error of a context that
// has ended. err can be nil.
func withContextError(ended, err error) error {
	switch {
	case err == nil:
		return ended
	case errors.Is(err, ended):
		return err
	default:
		return fmt.Errorf("%w: %w", ended, err)
	}
}
