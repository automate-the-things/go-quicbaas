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
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// TestIssuanceIsNotRetried drops the connection of every tool call. A minting
// call reaches the server once, because the first attempt may have issued a
// certificate; a read is retried.
func TestIssuanceIsNotRetried(t *testing.T) {
	for _, tc := range []struct {
		method string
		req    any
		once   bool
	}{
		{"IssueCertificate", &xkmstransport.IssueCertificateRequest{CommonName: "alice", Profile: "client"}, true},
		{"SignCSR", &xkmstransport.SignCSRRequest{CSRPEM: []byte("CSR"), Profile: "client"}, true},
		{"IsRevoked", &xkmstransport.IsRevokedRequest{SerialNumber: "1"}, false},
	} {
		t.Run(tc.method, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if bytes.Contains(body, []byte(`"tools/call"`)) {
					calls.Add(1)
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{"tools":{}},"serverInfo":{"name":"t","version":"1"}}}`))
			}))
			defer srv.Close()
			_, err := newBodySecretTransport(t, srv).Request(context.Background(), trustedCAServiceName, tc.method, tc.req)
			if err == nil {
				t.Fatal("the dropped call succeeded")
			}
			got := calls.Load()
			if tc.once && got != 1 {
				t.Fatalf("%s reached the server %d times, want 1", tc.method, got)
			}
			if !tc.once && got < 2 {
				t.Fatalf("%s reached the server %d times, want a retry", tc.method, got)
			}
		})
	}
}
