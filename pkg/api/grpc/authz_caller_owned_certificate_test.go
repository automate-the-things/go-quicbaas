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

package grpc

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// TestCallerOwnedMethods_BoundTokenNeedsItsCertificate: a token bound to a
// client certificate reaches the handler only on a connection whose verified
// client certificate is that one. A certificate named in metadata counts for
// nothing. A token without a binding needs no certificate.
func TestCallerOwnedMethods_BoundTokenNeedsItsCertificate(t *testing.T) {
	bound, other := grpcTestCert(t), grpcTestCert(t)
	sum := sha256.Sum256(bound.Raw)
	thumbprint := base64.RawURLEncoding.EncodeToString(sum[:])

	bearer := func(auth credentials.AuthInfo) context.Context {
		return peer.NewContext(ctxWithBearer("good"), &peer.Peer{Addr: &net.UnixAddr{}, AuthInfo: auth})
	}
	verified := func(cert *x509.Certificate) context.Context {
		return bearer(credentials.TLSInfo{State: tls.ConnectionState{
			PeerCertificates: []*x509.Certificate{cert},
			VerifiedChains:   [][]*x509.Certificate{{cert}},
		}})
	}
	named := metadata.NewIncomingContext(bearer(credentials.TLSInfo{}), metadata.Pairs(
		"authorization", "Bearer good",
		"x-forwarded-client-cert", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: bound.Raw})),
		"x5t#s256", thumbprint,
	))
	unverified := bearer(credentials.TLSInfo{State: tls.ConnectionState{PeerCertificates: []*x509.Certificate{bound}}})

	binding := &platformtoken.Confirmation{X5TS256: thumbprint}
	for name, tc := range map[string]struct {
		ctx  context.Context
		cnf  *platformtoken.Confirmation
		want codes.Code
	}{
		"its certificate":                    {verified(bound), binding, codes.OK},
		"another certificate":                {verified(other), binding, codes.Unauthenticated},
		"no certificate":                     {bearer(credentials.TLSInfo{}), binding, codes.Unauthenticated},
		"its certificate, not verified":      {unverified, binding, codes.Unauthenticated},
		"its certificate in metadata":        {named, binding, codes.Unauthenticated},
		"Unix socket":                        {bearer(nil), binding, codes.Unauthenticated},
		"no peer":                            {ctxWithBearer("good"), binding, codes.Unauthenticated},
		"no binding, no certificate":         {bearer(credentials.TLSInfo{}), nil, codes.OK},
		"no binding, Unix socket":            {bearer(nil), &platformtoken.Confirmation{}, codes.OK},
		"no binding, connection certificate": {verified(other), nil, codes.OK},
	} {
		for _, method := range callerOwnedMethodNames {
			authorizer := &fakeAuthenticatingAuthorizer{fakeValidatorAuthorizer: fakeValidatorAuthorizer{
				token:    "good",
				authzCtx: &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1", Confirmation: tc.cnf},
			}}
			for kind, err := range callCallerOwned(t, tc.ctx, authorizer, method) {
				assert.Equal(t, tc.want, status.Code(err), "%s, %s (%s): %v", method, name, kind, err)
			}
		}
	}
}
