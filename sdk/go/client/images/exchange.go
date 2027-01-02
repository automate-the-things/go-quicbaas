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

package images

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// ServiceName is the transport service name of the OCI registry exchange.
// A transport carries an ExchangeRequest to the node's /v2 registry over
// its own connection: gRPC through OCIRegistryService.Exchange, REST and
// QUIC as the /v2 HTTP request itself.
const ServiceName = "quicbaas.ociregistry.v1.OCIRegistryService"

// ExchangeMethod is the transport method name of the exchange.
const ExchangeMethod = "Exchange"

// ExchangeBaseURL is the base URL a Client takes when its requests go over
// the client's transport. It is a placeholder: the round tripper refuses
// any other host, so a redirect or absolute Location URL never leaves the
// transport.
const ExchangeBaseURL = "http://oci-registry.invalid"

// ExchangeMaxBody bounds one exchange's request and response bodies at
// 9 MiB, below the 10 MB gRPC message cap.
const ExchangeMaxBody = 9 << 20

// ExchangeRequest is one /v2 distribution request.
type ExchangeRequest struct {
	Method   string
	Path     string
	RawQuery string
	Header   http.Header
	Body     []byte
}

// ExchangeResponse is the registry's response to an ExchangeRequest.
type ExchangeResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

// exchangeRoundTripper sends each HTTP request as an ExchangeRequest over
// a transport.
type exchangeRoundTripper struct {
	t transport.Transport
}

// NewExchangeRoundTripper returns an http.RoundTripper that sends registry
// requests over t, the client's existing transport. It accepts only
// requests for ExchangeBaseURL's host.
func NewExchangeRoundTripper(t transport.Transport) http.RoundTripper {
	return &exchangeRoundTripper{t: t}
}

// RoundTrip implements http.RoundTripper.
func (rt *exchangeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	base, _ := url.Parse(ExchangeBaseURL)
	if req.URL == nil || req.URL.Scheme != base.Scheme || req.URL.Host != base.Host {
		return nil, fmt.Errorf("images: refusing a request outside the client's transport: %v", req.URL)
	}
	if rt.t == nil {
		return nil, fmt.Errorf("images: no transport")
	}
	var body []byte
	if req.Body != nil {
		b, err := io.ReadAll(io.LimitReader(req.Body, ExchangeMaxBody+1))
		if err != nil {
			return nil, err
		}
		if len(b) > ExchangeMaxBody {
			return nil, fmt.Errorf("images: request body exceeds %d bytes", ExchangeMaxBody)
		}
		body = b
	}
	ctx := req.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := rt.t.Request(ctx, ServiceName, ExchangeMethod, &ExchangeRequest{
		Method:   req.Method,
		Path:     req.URL.EscapedPath(),
		RawQuery: req.URL.RawQuery,
		Header:   req.Header.Clone(),
		Body:     body,
	})
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*ExchangeResponse)
	if !ok || resp == nil {
		return nil, fmt.Errorf("images: unexpected exchange response %T", out)
	}
	header := resp.Header
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", resp.Status, http.StatusText(resp.Status)),
		StatusCode:    resp.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          io.NopCloser(bytes.NewReader(resp.Body)),
		ContentLength: int64(len(resp.Body)),
		Request:       req,
	}, nil
}
