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
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// exchangeTransport is a transport.Transport that records Request calls
// and answers each with resp.
type exchangeTransport struct {
	transport.Transport
	calls []*ExchangeRequest
	svc   []string
	resp  *ExchangeResponse
}

func (e *exchangeTransport) Request(_ context.Context, service, method string, req interface{}) (interface{}, error) {
	r, _ := req.(*ExchangeRequest)
	e.calls = append(e.calls, r)
	e.svc = append(e.svc, service+"/"+method)
	return e.resp, nil
}

func TestExchangeRoundTripper_SendsOverTransport(t *testing.T) {
	et := &exchangeTransport{resp: &ExchangeResponse{
		Status: http.StatusCreated,
		Header: http.Header{"Docker-Content-Digest": []string{"sha256:abc"}},
		Body:   []byte("ok"),
	}}
	rt := NewExchangeRoundTripper(et)

	req, err := http.NewRequest(http.MethodPut, ExchangeBaseURL+"/v2/team/app/manifests/v1?x=1", bytes.NewReader([]byte("manifest")))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	require.Len(t, et.calls, 1)
	require.Equal(t, ServiceName+"/"+ExchangeMethod, et.svc[0])
	got := et.calls[0]
	require.Equal(t, http.MethodPut, got.Method)
	require.Equal(t, "/v2/team/app/manifests/v1", got.Path)
	require.Equal(t, "x=1", got.RawQuery)
	require.Equal(t, "application/vnd.oci.image.manifest.v1+json", got.Header.Get("Content-Type"))
	require.Equal(t, []byte("manifest"), got.Body)

	require.Equal(t, http.StatusCreated, resp.StatusCode)
	require.Equal(t, "sha256:abc", resp.Header.Get("Docker-Content-Digest"))
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "ok", string(b))
}

func TestExchangeRoundTripper_RefusesOtherHosts(t *testing.T) {
	et := &exchangeTransport{resp: &ExchangeResponse{Status: http.StatusOK}}
	rt := NewExchangeRoundTripper(et)

	for _, u := range []string{"http://registry.example/v2/", "https://oci-registry.invalid/v2/"} {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		require.NoError(t, err)
		_, err = rt.RoundTrip(req)
		require.Error(t, err, u)
	}
	require.Empty(t, et.calls)
}

func TestExchangeRoundTripper_OversizeBody(t *testing.T) {
	et := &exchangeTransport{resp: &ExchangeResponse{Status: http.StatusOK}}
	rt := NewExchangeRoundTripper(et)

	req, err := http.NewRequest(http.MethodPatch, ExchangeBaseURL+"/v2/team/app/blobs/uploads/u1",
		strings.NewReader(strings.Repeat("x", ExchangeMaxBody+1)))
	require.NoError(t, err)
	_, err = rt.RoundTrip(req)
	require.Error(t, err)
	require.Empty(t, et.calls)
}

func TestExchangeRoundTripper_ClientFollowsInTransportRedirect(t *testing.T) {
	et := &exchangeTransport{resp: &ExchangeResponse{
		Status: http.StatusTemporaryRedirect,
		Header: http.Header{"Location": []string{"http://elsewhere.example/blob"}},
	}}
	hc := &http.Client{Transport: NewExchangeRoundTripper(et)}

	resp, err := hc.Get(ExchangeBaseURL + "/v2/team/app/blobs/sha256:abc")
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err, "a redirect off the transport was followed")
	require.Len(t, et.calls, 1)
}
