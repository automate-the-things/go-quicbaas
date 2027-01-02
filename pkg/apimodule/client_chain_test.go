//go:build rest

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

package apimodule

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
)

// acmeAdminSAN is the SPIFFE ID of the certificate the tests below present.
const acmeAdminSAN = "spiffe://acme/user/admin"

var (
	errChainRefused     = errors.New("issuer is not in the trust pool")
	errVerifierNotReady = errors.New("trust pool not wired")
)

// trustStateError is a verifier error that says the trust state was not
// readable, as go-qrdb's trust pool reports it.
type trustStateError struct{}

func (trustStateError) Error() string               { return "trust store unreadable" }
func (trustStateError) TrustStateUnavailable() bool { return true }

// fixedVerifier is an issuer verifier that accepts every chain, or refuses it
// with err, and counts how often it was asked.
type fixedVerifier struct {
	err   error
	asked int
}

func (v *fixedVerifier) VerifyPeerChain(_ context.Context, leaf *x509.Certificate, _ []*x509.Certificate) ([]*x509.Certificate, error) {
	v.asked++
	if v.err != nil {
		return nil, v.err
	}
	return []*x509.Certificate{leaf}, nil
}

func (v *fixedVerifier) IsClusterCA(context.Context, *x509.Certificate) bool { return false }

func (v *fixedVerifier) VerifyIssuer(context.Context, string, []*x509.Certificate) error { return nil }

// resolver returns the IssuerVerifierResolver that yields v.
func (v *fixedVerifier) resolver() IssuerVerifierResolver {
	return func() (qrdbsdk.IssuerVerifier, error) { return v, nil }
}

// presentedLeaf returns the TLS state the node's listeners deliver: the
// certificate is presented and VerifiedChains is empty.
func presentedLeaf(t *testing.T, spiffeID string, ou ...string) *tls.ConnectionState {
	t.Helper()
	state := verifiedLeaf(t, spiffeID, ou...)
	return &tls.ConnectionState{
		HandshakeComplete: true,
		PeerCertificates:  state.VerifiedChains[0],
	}
}

// certLoginRouterResolving mounts the certificate-login probe with the given
// revocation checker and verifier resolver.
func certLoginRouterResolving(t *testing.T, revocation qrdbsdk.RevocationChecker, verifier IssuerVerifierResolver) http.Handler {
	t.Helper()
	hosted, err := NewCertLoginTenantModule(&tenantProbeModule{}, fixtureTrustDomain, XKMSCertLoginRoutes, revocation, verifier)
	require.NoError(t, err)
	router := chi.NewRouter()
	mount := func(method, pattern string, h http.HandlerFunc) { router.MethodFunc(method, pattern, h) }
	hosted.RegisterHTTP(qrdbserver.NewModuleHTTPRegistrar(router,
		func(method, pattern string, _ qrdbsdk.Permission, h http.HandlerFunc) { mount(method, pattern, h) },
		mount, mount))
	return router
}

func TestCertLogin_PresentedCertificateIsBoundToItsTenant(t *testing.T) {
	verifier := &fixedVerifier{}
	revocation := &revocationAnswer{}
	state := presentedLeaf(t, acmeAdminSAN, "acme")

	rec := serveCertLogin(certLoginRouterResolving(t, revocation, verifier.resolver()), certLoginRoute, state)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, qrdbsdk.NormalizeTenantID("acme"), rec.Body.String())
	assert.Equal(t, 1, verifier.asked, "the chain is resolved once for a request")
	assert.Same(t, state.PeerCertificates[0], revocation.asked, "revocation is checked on the resolved leaf")
	assert.Empty(t, state.VerifiedChains, "the connection's own state is not changed")
}

func TestCertLogin_RevokedCertificateIsRefusedWithEmptyVerifiedChains(t *testing.T) {
	rec := serveCertLogin(certLoginRouterResolving(t, &revocationAnswer{revoked: true}, (&fixedVerifier{}).resolver()),
		certLoginRoute, presentedLeaf(t, acmeAdminSAN, "acme"))

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.NotContains(t, rec.Body.String(), "acme")
}

// refusedChains lists every way a presented certificate fails to resolve.
func refusedChains() []struct {
	name     string
	resolver IssuerVerifierResolver
	http     int
	grpc     codes.Code
} {
	return []struct {
		name     string
		resolver IssuerVerifierResolver
		http     int
		grpc     codes.Code
	}{
		{"verifier refuses", (&fixedVerifier{err: errChainRefused}).resolver(), http.StatusUnauthorized, codes.Unauthenticated},
		{"trust state unreadable", (&fixedVerifier{err: trustStateError{}}).resolver(), http.StatusServiceUnavailable, codes.Unavailable},
		{"resolver fails", func() (qrdbsdk.IssuerVerifier, error) { return nil, errVerifierNotReady }, http.StatusServiceUnavailable, codes.Unavailable},
		{"resolver yields no verifier", func() (qrdbsdk.IssuerVerifier, error) { return nil, nil }, http.StatusServiceUnavailable, codes.Unavailable},
		{"no resolver", nil, http.StatusServiceUnavailable, codes.Unavailable},
	}
}

func TestCertLogin_UnresolvedCertificateIsRefused(t *testing.T) {
	for _, tt := range refusedChains() {
		t.Run(tt.name, func(t *testing.T) {
			revocation := &revocationAnswer{}

			rec := serveCertLogin(certLoginRouterResolving(t, revocation, tt.resolver), certLoginRoute, presentedLeaf(t, acmeAdminSAN, "acme"))

			assert.Equal(t, tt.http, rec.Code)
			assert.NotContains(t, rec.Body.String(), noTenant, "the handler must not run as for a request without a certificate")
			assert.Nil(t, revocation.asked)
		})
	}
}

func TestCertLogin_NoCertificatePassesWithoutAskingTheVerifier(t *testing.T) {
	verifier := &fixedVerifier{err: errChainRefused}
	router := certLoginRouterResolving(t, &revocationAnswer{revoked: true}, verifier.resolver())

	for name, state := range map[string]*tls.ConnectionState{"no TLS": nil, "TLS without a certificate": {HandshakeComplete: true}} {
		t.Run(name, func(t *testing.T) {
			rec := serveCertLogin(router, certLoginRoute, state)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, noTenant, rec.Body.String())
		})
	}
	assert.Zero(t, verifier.asked)
}

// Every REST route of the module refuses a certificate that does not resolve,
// and hands its handler the resolved state otherwise.
func TestRegisterHTTP_ResolvesTheClientCertificate(t *testing.T) {
	routes := func(verifier IssuerVerifierResolver) []captured {
		srv := newModuleRESTServer(t)
		m, err := NewModule(newHTTPModule(t, nil).resolve, newTestLogger(t),
			WithRESTServer(func() *restapi.Server { return srv }), WithIssuerVerifier(verifier))
		require.NoError(t, err)
		reg, recs := newCaptureRegistrar()
		m.RegisterHTTP(reg)
		require.NotEmpty(t, *recs)
		return *recs
	}

	for _, route := range routes((&fixedVerifier{err: errChainRefused}).resolver()) {
		req := httptest.NewRequest(route.method, "/", nil)
		req.TLS = presentedLeaf(t, acmeAdminSAN, "acme")
		rec := httptest.NewRecorder()
		route.handler(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "%s %s", route.method, route.pattern)
	}

	var seen, bound *tls.ConnectionState
	handler := withResolvedChain(func(_ http.ResponseWriter, r *http.Request) {
		seen, bound = r.TLS, qrdbsdk.TLSStateFromContext(r.Context())
	}, (&fixedVerifier{}).resolver())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.TLS = presentedLeaf(t, acmeAdminSAN, "acme")
	handler(httptest.NewRecorder(), req.WithContext(qrdbsdk.WithTLSState(req.Context(), req.TLS)))
	require.NotNil(t, seen)
	require.NotEmpty(t, seen.VerifiedChains)
	assert.Same(t, req.TLS.PeerCertificates[0], seen.VerifiedChains[0][0])
	assert.Same(t, seen, bound, "the context carries the resolved state too")
}

// A bearer token never stands in for a presented certificate, also when the
// listener left VerifiedChains empty.
func TestAuthenticateHTTP_PresentedCertificateIsNeverReplacedByABearer(t *testing.T) {
	m := newHTTPModule(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer token")

	_, err := m.AuthenticateHTTP(req)
	require.Error(t, err, "a request without a certificate reaches the token chain")

	req.TLS = presentedLeaf(t, acmeAdminSAN, "acme")
	identity, err := m.AuthenticateHTTP(req)
	require.NoError(t, err)
	assert.Nil(t, identity)
}

// chainProbeDesc describes a service whose unary and streaming methods record
// the tenant bound to their context.
func chainProbeDesc(tenant *string) *grpc.ServiceDesc {
	record := func(ctx context.Context) {
		bound, ok := qrdbsdk.TenantFromContext(ctx)
		if !ok {
			bound = noTenant
		}
		*tenant = bound
	}
	return &grpc.ServiceDesc{
		ServiceName: "probe.Probe",
		Methods: []grpc.MethodDesc{{MethodName: "Get", Handler: func(_ any, ctx context.Context, _ func(any) error, chain grpc.UnaryServerInterceptor) (any, error) {
			return chain(ctx, nil, nil, func(ctx context.Context, _ any) (any, error) {
				record(ctx)
				return struct{}{}, nil
			})
		}}},
		Streams: []grpc.StreamDesc{{StreamName: "Watch", ServerStreams: true, Handler: func(_ any, ss grpc.ServerStream) error {
			record(ss.Context())
			return nil
		}}},
	}
}

// chainContexts returns state as each transport delivers it: in the gRPC
// peer's TLSInfo, or bound to the context as the QUIC transport does.
func chainContexts(state *tls.ConnectionState) map[string]context.Context {
	return map[string]context.Context{
		"grpc": peer.NewContext(context.Background(), &peer.Peer{AuthInfo: credentials.TLSInfo{State: *state}}),
		"quic": qrdbsdk.WithTLSState(context.Background(), state),
	}
}

// callChainProbe runs both methods of the probe service on ctx and returns
// each one's error and the tenant it saw ("" when it did not run).
func callChainProbe(ctx context.Context, verifier IssuerVerifierResolver) map[string]struct {
	tenant string
	err    error
} {
	var tenant string
	desc := lazyServiceDesc(chainProbeDesc(&tenant), func() (any, error) { return struct{}{}, nil },
		fixtureTrustDomain, verifier, nil, nil)
	type outcome = struct {
		tenant string
		err    error
	}
	out := map[string]outcome{}
	_, err := desc.Methods[0].Handler(nil, ctx, nil, nil)
	out["unary"] = outcome{tenant, err}
	tenant = ""
	err = desc.Streams[0].Handler(nil, &subjectProbeStream{ctx: ctx})
	out["stream"] = outcome{tenant, err}
	return out
}

func TestLazyServiceDesc_PresentedCertificateIsBoundToItsTenant(t *testing.T) {
	for transport, ctx := range chainContexts(presentedLeaf(t, acmeAdminSAN, "acme")) {
		for kind, got := range callChainProbe(ctx, (&fixedVerifier{}).resolver()) {
			t.Run(transport+" "+kind, func(t *testing.T) {
				require.NoError(t, got.err)
				assert.Equal(t, qrdbsdk.NormalizeTenantID("acme"), got.tenant)
			})
		}
	}
}

func TestLazyServiceDesc_UnresolvedCertificateIsRefused(t *testing.T) {
	for _, tt := range refusedChains() {
		for transport, ctx := range chainContexts(presentedLeaf(t, acmeAdminSAN, "acme")) {
			for kind, got := range callChainProbe(ctx, tt.resolver) {
				t.Run(tt.name+" "+transport+" "+kind, func(t *testing.T) {
					require.Error(t, got.err)
					assert.Equal(t, tt.grpc, status.Code(got.err))
					assert.Empty(t, got.tenant, "the method must not run")
				})
			}
		}
	}
}

func TestLazyServiceDesc_NoCertificateStaysUnbound(t *testing.T) {
	verifier := &fixedVerifier{err: errChainRefused}
	contexts := chainContexts(&tls.ConnectionState{HandshakeComplete: true})
	contexts["no TLS"] = context.Background()
	for transport, ctx := range contexts {
		for kind, got := range callChainProbe(ctx, verifier.resolver()) {
			t.Run(transport+" "+kind, func(t *testing.T) {
				require.NoError(t, got.err)
				assert.Equal(t, noTenant, got.tenant)
			})
		}
	}
	assert.Zero(t, verifier.asked)
}

func TestClientCertificateError_NamesNoCertificateAndKeepsItsCause(t *testing.T) {
	err := &ClientCertificateError{Cause: errChainRefused}
	require.ErrorIs(t, err, errChainRefused)
	assert.NotContains(t, err.Error(), errChainRefused.Error())
	assert.NotEqual(t, err.ErrorCode(), (&ClientCertificateError{Retryable: true}).ErrorCode())
}
