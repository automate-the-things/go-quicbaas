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

package mcp

import (
	"context"
	"net/http"
	"sync/atomic"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// statusRecorder holds the HTTP status of the last response to a request made
// with its context, or 0 when the last hop got no response. mcp-go reports
// most refusals as untyped errors, so the status is observed here instead.
type statusRecorder struct {
	last atomic.Int32
}

func (r *statusRecorder) status() int {
	return int(r.last.Load())
}

// statusRecorderKey carries a *statusRecorder in a request context.
type statusRecorderKey struct{}

// withStatusRecorder returns ctx carrying a new recorder, and the recorder.
func withStatusRecorder(ctx context.Context) (context.Context, *statusRecorder) {
	rec := &statusRecorder{}
	return context.WithValue(ctx, statusRecorderKey{}, rec), rec
}

// statusRoundTripper records each response's status in the recorder of the
// request's context. A request without one passes straight through. Neither
// the request nor the response is changed.
type statusRoundTripper struct {
	base http.RoundTripper
}

func (rt *statusRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec, ok := req.Context().Value(statusRecorderKey{}).(*statusRecorder)
	if !ok {
		return rt.base.RoundTrip(req)
	}
	rec.last.Store(0)
	resp, err := rt.base.RoundTrip(req)
	if err == nil && resp != nil {
		rec.last.Store(int32(resp.StatusCode)) //nolint:gosec // an HTTP status fits an int32
	}
	return resp, err
}

// convertCallError is convertHTTPError for a call made with rec's context: a
// failure it can only name a connection error is forbidden when the server
// answered HTTP 403. A more specific code, such as that of a JSON-RPC error
// in the body, is kept.
func (t *Transport) convertCallError(rec *statusRecorder, err error, op string) error {
	converted := t.convertHTTPError(err, op)
	if errors.Code(converted) == errors.CodeConnection && rec.status() == http.StatusForbidden {
		return errors.Wrap(err, errors.CodeForbidden, op, "forbidden")
	}
	return converted
}
