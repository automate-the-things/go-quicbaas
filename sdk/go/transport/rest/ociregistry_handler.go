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

package rest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// handleOCIRegistryRequest sends an images.ExchangeRequest as the /v2 HTTP
// request itself, with the transport's own HTTP client, under the base
// path. The response body is bounded by images.ExchangeMaxBody.
func (t *Transport) handleOCIRegistryRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	if method != images.ExchangeMethod {
		return nil, fmt.Errorf("unsupported OCI registry method: %s", method)
	}
	r, ok := req.(*images.ExchangeRequest)
	if !ok || r == nil {
		return nil, fmt.Errorf("OCI registry exchange: unexpected request %T", req)
	}
	target := t.baseURL + t.basePath + r.Path
	if r.RawQuery != "" {
		target += "?" + r.RawQuery
	}
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		return nil, err
	}
	for name, values := range r.Header {
		for _, v := range values {
			httpReq.Header.Add(name, v)
		}
	}
	resp, err := sameOriginClient(t.client).Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, images.ExchangeMaxBody+1))
	if err != nil {
		return nil, err
	}
	if len(data) > images.ExchangeMaxBody {
		return nil, fmt.Errorf("OCI registry exchange: response body exceeds %d bytes", images.ExchangeMaxBody)
	}
	return &images.ExchangeResponse{Status: resp.StatusCode, Header: resp.Header, Body: data}, nil
}

// sameOriginClient returns a copy of c that follows a redirect only to the
// origin of the first request. A redirect to another origin is not followed:
// its response goes back to the images client, which refuses it, so the
// registry session, attestation evidence and authorization headers are never
// sent to another host.
func sameOriginClient(c *http.Client) *http.Client {
	if c == nil {
		c = transport.NewTLS13Client(0)
	}
	cp := *c
	next := c.CheckRedirect
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		first := via[0].URL
		if req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
			return http.ErrUseLastResponse
		}
		if next != nil {
			return next(req, via)
		}
		if len(via) >= 10 {
			return fmt.Errorf("OCI registry exchange: stopped after %d redirects", len(via))
		}
		return nil
	}
	return &cp
}
