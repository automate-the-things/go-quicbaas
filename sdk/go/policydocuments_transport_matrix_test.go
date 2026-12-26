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

package quicbaas

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/grpc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/quic"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/unix"
)

// TestPolicyDocumentTransportSupportMatrix pins that every transport carries
// the policy documents service: each declares policydocuments.CapableTransport
// and the client never refuses it as Unimplemented.
func TestPolicyDocumentTransportSupportMatrix(t *testing.T) {
	cases := []struct {
		name string
		tr   transport.Transport
	}{
		{"rest", &rest.Transport{}},
		{"quic", &quic.Transport{}},
		{"grpc", &grpc.Transport{}},
		{"unix", &unix.Transport{}},
		{"mcp", &mcp.Transport{}},
		{"embedded", &embedded.Transport{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capable, declared := tc.tr.(policydocuments.CapableTransport)
			if !declared || !capable.SupportsPolicyDocuments() {
				t.Fatalf("transport %q does not carry the policy documents service", tc.name)
			}
			// An empty kind is refused by the client before any traffic.
			_, err := policydocuments.NewClient(tc.tr).Get(context.Background(), &policydocuments.GetRequest{Name: "n"})
			if errors.IsUnimplemented(err) {
				t.Fatalf("transport %q is refused as unwired: %v", tc.name, err)
			}
			if !errors.IsInvalidInput(err) {
				t.Fatalf("transport %q: an empty kind = %v, want InvalidInput", tc.name, err)
			}
		})
	}
}
