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
	"net/http/httptest"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/registrytest"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// handlerTransport carries each exchange to an in-process registry and,
// like the real transports, refuses a response body above ExchangeMaxBody.
type handlerTransport struct {
	transport.Transport
	h http.Handler
}

func (h *handlerTransport) Request(ctx context.Context, _, _ string, req interface{}) (interface{}, error) {
	r, ok := req.(*ExchangeRequest)
	if !ok {
		return nil, fmt.Errorf("unexpected request %T", req)
	}
	hr := httptest.NewRequestWithContext(ctx, r.Method, r.Path+"?"+r.RawQuery, bytes.NewReader(r.Body))
	hr.Header = r.Header.Clone()
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, hr)
	body, _ := io.ReadAll(rec.Result().Body)
	if len(body) > ExchangeMaxBody {
		return nil, fmt.Errorf("response body exceeds %d bytes", ExchangeMaxBody)
	}
	return &ExchangeResponse{Status: rec.Code, Header: rec.Header(), Body: body}, nil
}

// TestClient_LayerAboveExchangeCap pushes and pulls a 12 MiB layer through
// the exchange: the push goes as chunked PATCHes and the pull as ranged
// GETs, each under ExchangeMaxBody.
func TestClient_LayerAboveExchangeCap(t *testing.T) {
	reg := registrytest.New(ExchangeMaxBody)
	hc := &http.Client{Transport: NewExchangeRoundTripper(&handlerTransport{h: reg})}
	c, err := NewClient(ExchangeBaseURL, WithHTTPClient(hc))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	layer := bytes.Repeat([]byte("0123456789abcdef"), 12<<20/16)
	ctx := context.Background()

	digest, err := c.PushBlob(ctx, "team/app", layer)
	if err != nil {
		t.Fatalf("PushBlob 12 MiB: %v", err)
	}
	if stored, ok := reg.Blob(digest); !ok || !bytes.Equal(stored, layer) {
		t.Fatal("registry does not hold the pushed layer")
	}
	got, err := c.GetBlob(ctx, "team/app", digest)
	if err != nil {
		t.Fatalf("GetBlob 12 MiB: %v", err)
	}
	if !bytes.Equal(got, layer) {
		t.Fatal("pulled layer differs from the pushed one")
	}
	maxReq, maxResp, patches, ranged := reg.Stats()
	if maxReq > transferChunkBytes || maxResp > transferChunkBytes {
		t.Fatalf("largest request %d / response %d exceeds the transfer chunk %d", maxReq, maxResp, transferChunkBytes)
	}
	if patches < 2 || ranged < 2 {
		t.Fatalf("patches = %d, ranged GETs = %d; want the layer split into at least two of each", patches, ranged)
	}

	// A small layer still goes in one request and comes back whole.
	small := []byte("small layer")
	d, err := c.PushBlob(ctx, "team/app", small)
	if err != nil {
		t.Fatalf("PushBlob small: %v", err)
	}
	if got, err := c.GetBlob(ctx, "team/app", d); err != nil || !bytes.Equal(got, small) {
		t.Fatalf("GetBlob small = %q, %v", got, err)
	}
	empty, err := c.PushBlob(ctx, "team/app", nil)
	if err != nil {
		t.Fatalf("PushBlob empty: %v", err)
	}
	if got, err := c.GetBlob(ctx, "team/app", empty); err != nil || len(got) != 0 {
		t.Fatalf("GetBlob empty = %q, %v", got, err)
	}
}

func TestParseContentRange(t *testing.T) {
	for _, tc := range []struct {
		in             string
		ok             bool
		start, end, to int64
	}{
		{"bytes 0-9/20", true, 0, 9, 20},
		{"bytes 10-19/20", true, 10, 19, 20},
		{"bytes 10-20/20", false, 0, 0, 0},
		{"bytes 5-4/20", false, 0, 0, 0},
		{"bytes */20", false, 0, 0, 0},
		{"0-9/20", false, 0, 0, 0},
		{fmt.Sprintf("bytes 0-%d/%d", transferChunkBytes, transferChunkBytes+1), false, 0, 0, 0},
	} {
		s, e, to, err := parseContentRange(tc.in)
		if (err == nil) != tc.ok || s != tc.start || e != tc.end || to != tc.to {
			t.Errorf("parseContentRange(%q) = %d,%d,%d,%v; want ok=%v %d,%d,%d", tc.in, s, e, to, err, tc.ok, tc.start, tc.end, tc.to)
		}
	}
}
