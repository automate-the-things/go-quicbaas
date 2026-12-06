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
	resp, err := t.client.Do(httpReq)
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
