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
	"crypto/tls"
	"crypto/x509"
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

func newPeerTLSState() *tls.ConnectionState {
	return &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Raw: []byte("peer")}}}
}

// TestWithTLSState_ReadByQRDBAuth proves a context built by the SDK helper is
// read back unchanged by go-qrdb's auth layer and its SDK getter.
func TestWithTLSState_ReadByQRDBAuth(t *testing.T) {
	cs := newPeerTLSState()
	ctx := WithTLSState(context.Background(), cs)

	if got := qrdbauth.TLSStateFromContext(ctx); got != cs {
		t.Fatalf("qrdbauth.TLSStateFromContext = %p, want %p", got, cs)
	}
	if got := qrdbsdk.TLSStateFromContext(ctx); got != cs {
		t.Fatalf("qrdbsdk.TLSStateFromContext = %p, want %p", got, cs)
	}
}

// TestTLSStateFromContext_ReadsQRDBAuthValue proves the SDK getter reads a
// state that go-qrdb's auth layer stored.
func TestTLSStateFromContext_ReadsQRDBAuthValue(t *testing.T) {
	cs := newPeerTLSState()
	ctx := qrdbauth.WithTLSState(context.Background(), cs)

	if got := TLSStateFromContext(ctx); got != cs {
		t.Fatalf("TLSStateFromContext = %p, want %p", got, cs)
	}
}

// TestTLSStateFromContext_NoneIsNil proves a context with no state yields nil,
// so callers fail closed.
func TestTLSStateFromContext_NoneIsNil(t *testing.T) {
	if got := TLSStateFromContext(context.Background()); got != nil {
		t.Fatalf("TLSStateFromContext(empty) = %p, want nil", got)
	}
}
