// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC

package rest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/bodysecret"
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
	// The errors of this request may name a signed URL, so only the context
	// given to SanitizeError is marked. The request keeps ctx: it carries a
	// credential only when its headers say so.
	httpReq, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		return nil, bodysecret.SanitizeError(bodysecret.With(ctx), err)
	}
	for name, values := range r.Header {
		for _, v := range values {
			httpReq.Header.Add(name, v)
		}
	}
	resp, err := sameOriginClient(t.client).Do(httpReq)
	if err != nil {
		return nil, bodysecret.SanitizeError(bodysecret.With(ctx), err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, images.ExchangeMaxBody+1))
	if err != nil {
		return nil, bodysecret.SanitizeError(bodysecret.With(ctx), err)
	}
	if len(data) > images.ExchangeMaxBody {
		return nil, fmt.Errorf("OCI registry exchange: response body exceeds %d bytes", images.ExchangeMaxBody)
	}
	return &images.ExchangeResponse{Status: resp.StatusCode, Header: resp.Header, Body: data}, nil
}

// sameOriginClient returns a copy of c whose redirects are decided in this
// order:
//
//  1. transport.CredentialRedirectPolicy: a request that carries a credential
//     and is redirected to another host, another port or plain HTTP fails with
//     transport.ErrInsecureRedirect, as on every other REST call.
//  2. The same-origin rule: any other redirect to another origin is not
//     followed. Its response goes back to the images client, which refuses it,
//     so the registry session and attestation evidence are never sent to
//     another host.
//  3. c's own CheckRedirect, for a redirect within the origin. Without one, at
//     most ten requests are made.
func sameOriginClient(c *http.Client) *http.Client {
	if c == nil {
		c = transport.NewTLS13Client(0)
	}
	cp := *c
	next := c.CheckRedirect
	cp.CheckRedirect = transport.CredentialRedirectPolicy(func(req *http.Request, via []*http.Request) error {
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
	})
	return &cp
}
