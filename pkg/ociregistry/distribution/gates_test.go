// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package distribution

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

const (
	pusherID = "spiffe://t1/svc/pusher"
	otherID  = "spiffe://t1/svc/other"

	// testTenant is the tenant every test leaf names in its first Subject
	// OU: go-qrdb binds the tenant only when the OU and the trust domain of
	// the workload SPIFFE ID agree.
	testTenant = "t1"
)

// gateAttestor accepts any quote that carries a nonce, unless fail is set.
type gateAttestor struct{ fail bool }

func (a *gateAttestor) VerifyQuote(_ context.Context, _, _, _, nonce []byte) (map[int][]byte, error) {
	if a.fail {
		return nil, errors.New("quote signature does not verify")
	}
	if len(nonce) == 0 {
		return nil, errors.New("quote carries no nonce")
	}
	return map[int][]byte{0: make([]byte, 32)}, nil
}

func (a *gateAttestor) GenerateNonce(context.Context) ([]byte, error) {
	return make([]byte, 32), nil
}

// allowPolicy allows every request.
type allowPolicy struct{}

func (allowPolicy) Evaluate(context.Context, string, map[string]any) (*ociregistry.PolicyDecision, error) {
	return &ociregistry.PolicyDecision{Allow: true}, nil
}

type denyPolicy struct{}

func (denyPolicy) Evaluate(context.Context, string, map[string]any) (*ociregistry.PolicyDecision, error) {
	return &ociregistry.PolicyDecision{Allow: false, Reason: "denied by test policy"}, nil
}

// memSessions is an in-memory session store.
type memSessions struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *memSessions) Put(_ context.Context, entityType, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string][]byte{}
	}
	s.m[entityType+"/"+key] = value
	return nil
}

func (s *memSessions) Get(_ context.Context, entityType, key string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[entityType+"/"+key]
	return v, ok, nil
}

func (s *memSessions) Delete(_ context.Context, entityType, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, entityType+"/"+key)
	return nil
}

func newGateAuth(t *testing.T, attestor *gateAttestor) *ociregistry.RegistryAuthHandler {
	t.Helper()
	return newGateAuthWithPolicy(t, attestor, allowPolicy{})
}

func newGateAuthWithPolicy(t *testing.T, attestor *gateAttestor, policy ociregistry.PolicyEngine) *ociregistry.RegistryAuthHandler {
	t.Helper()
	h, err := ociregistry.NewRegistryAuthHandler(attestor, policy, &memSessions{})
	require.NoError(t, err)
	return h
}

// gateRouter mounts the challenge route and the distribution surface
// behind gates built from cfg.
func gateRouter(t *testing.T, auth *ociregistry.RegistryAuthHandler, cfg ociregistry.RegistryAttestationConfig) *mux.Router {
	t.Helper()
	gates, err := NewAttestedGates(workloadIdentity(t), auth, cfg)
	require.NoError(t, err)
	root := mux.NewRouter()
	if auth != nil {
		require.NoError(t, RegisterAttestationChallengeRoute(root, workloadIdentity(t), auth))
	}
	require.NoError(t, RegisterOCIDistRoutes(root, slog.Default(), newFakeOCIBackend(), gates, OCIDistLimits{}))
	return root
}

// peerRequest is a request whose connection presented a verified client
// certificate with uri as its URI SAN.
func peerRequest(t *testing.T, method, target, uri string) *http.Request {
	t.Helper()
	if uri == "" {
		return peerRequestURIs(t, method, target)
	}
	return peerRequestURIs(t, method, target, uri)
}

// peerRequestURIs builds a request whose verified leaf names testTenant in
// its Subject OU and carries every uri as a URI SAN, in order.
func peerRequestURIs(t *testing.T, method, target string, uris ...string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	leaf := &x509.Certificate{}
	leaf.Subject.OrganizationalUnit = []string{testTenant}
	for _, uri := range uris {
		u, err := url.Parse(uri)
		require.NoError(t, err)
		leaf.URIs = append(leaf.URIs, u)
	}
	req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{leaf}}}
	return req
}

func encodeEvidence(t *testing.T, clientID string, nonce []byte) string {
	t.Helper()
	data, err := json.Marshal(ociregistry.AttestationEvidence{
		Quote:     []byte("quote"),
		Signature: []byte("signature"),
		AIK:       []byte("aik"),
		ClientID:  clientID,
		PCRs:      map[int][]byte{0: make([]byte, 32)},
		Nonce:     nonce,
		Timestamp: time.Now(),
	})
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(data)
}

// evidenceFor issues a challenge to clientID and returns evidence over it.
func evidenceFor(t *testing.T, h *ociregistry.RegistryAuthHandler, clientID string) string {
	t.Helper()
	nonce, err := h.IssueChallenge(clientID)
	require.NoError(t, err)
	return encodeEvidence(t, clientID, nonce)
}

func serve(router http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func requireOCIError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	require.Equal(t, status, rec.Code, rec.Body.String())
	var body struct {
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Errors, 1)
	require.Equal(t, code, body.Errors[0].Code)
}

// attest runs a GET /v2/ with fresh evidence for pusherID and returns the
// session ID it opened.
func attest(t *testing.T, router http.Handler, h *ociregistry.RegistryAuthHandler) string {
	t.Helper()
	req := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	req.Header.Set(ociregistry.HeaderAttestationEvidence, evidenceFor(t, h, pusherID))
	rec := serve(router, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sid := rec.Header().Get(HeaderRegistrySession)
	require.NotEmpty(t, sid)
	return sid
}

func TestAttestedGates_NoIdentityIs401(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())

	rec := serve(router, httptest.NewRequest(http.MethodGet, "/v2/", nil))
	requireOCIError(t, rec, http.StatusUnauthorized, "UNAUTHORIZED")

	rec = serve(router, httptest.NewRequest(http.MethodPut, "/v2/repo/manifests/latest", nil))
	requireOCIError(t, rec, http.StatusUnauthorized, "UNAUTHORIZED")
}

func TestAttestedGates_UnverifiedOrNoURIIs401(t *testing.T) {
	router := gateRouter(t, newGateAuth(t, &gateAttestor{}), ociregistry.DefaultAttestationConfig())

	unverified := httptest.NewRequest(http.MethodGet, "/v2/", nil)
	unverified.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{}}}
	requireOCIError(t, serve(router, unverified), http.StatusUnauthorized, "UNAUTHORIZED")

	noURI := peerRequest(t, http.MethodGet, "/v2/", "")
	requireOCIError(t, serve(router, noURI), http.StatusUnauthorized, "UNAUTHORIZED")
}

func TestVerifiedWorkloadIdentity_TenantServiceID(t *testing.T) {
	identity := workloadIdentity(t)
	id, ok := identity(peerRequest(t, http.MethodGet, "/v2/", pusherID))
	require.True(t, ok)
	require.Equal(t, pusherID, id)

	id, ok = identity(httptest.NewRequest(http.MethodGet, "/v2/", nil))
	require.False(t, ok)
	require.Empty(t, id)

	unverified := httptest.NewRequest(http.MethodGet, "/v2/", nil)
	u, err := url.Parse(pusherID)
	require.NoError(t, err)
	unverified.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{URIs: []*url.URL{u}}}}
	id, ok = identity(unverified)
	require.False(t, ok)
	require.Empty(t, id)

	id, ok = identity(peerRequest(t, http.MethodGet, "/v2/", ""))
	require.False(t, ok)
	require.Empty(t, id)

	for _, notSPIFFE := range []string{
		"https://example.org/x",
		"spiffe://example.org",
		"spiffe://example.org/",
		"spiffe://example.org/w?x=1",
		"spiffe://user@example.org/w",
		"spiffe://example.org:8443/w",
	} {
		id, ok = identity(peerRequestURIs(t, http.MethodGet, "/v2/", notSPIFFE))
		require.False(t, ok, notSPIFFE)
		require.Empty(t, id, notSPIFFE)
	}

	id, ok = identity(peerRequestURIs(t, http.MethodGet, "/v2/",
		"https://example.org/x", "spiffe://t1/svc/a"))
	require.True(t, ok)
	require.Equal(t, "spiffe://t1/svc/a", id)
}

// TestVerifiedWorkloadIdentity_RefusesNonServicePeers: a verified peer
// whose SPIFFE ID is not a service ID under the tenant its Subject OU names
// carries no workload identity.
func TestVerifiedWorkloadIdentity_RefusesNonServicePeers(t *testing.T) {
	identity := workloadIdentity(t)
	for name, uris := range map[string][]string{
		"user kind":            {"spiffe://t1/user/alice"},
		"other tenant":         {"spiffe://t2/svc/pusher"},
		"cluster trust domain": {"spiffe://example.org/svc/pusher"},
		"non-workload path":    {"spiffe://t1/ns/build/sa/pusher"},
		"two tenants on leaf":  {"spiffe://t1/svc/pusher", "spiffe://t2/svc/pusher"},
	} {
		id, ok := identity(peerRequestURIs(t, http.MethodGet, "/v2/", uris...))
		require.False(t, ok, name)
		require.Empty(t, id, name)
	}

	for _, td := range []string{"", "  "} {
		f, err := VerifiedWorkloadIdentity(td)
		require.Error(t, err)
		require.Nil(t, f)
	}
}

// workloadIdentity is the registry's IdentityFunc pinned to the test
// trust domain.
func workloadIdentity(t *testing.T) IdentityFunc {
	t.Helper()
	identity, err := VerifiedWorkloadIdentity("example.org")
	require.NoError(t, err)
	return identity
}

func TestAttestedGates_UnattestedIs403ByDefault(t *testing.T) {
	router := gateRouter(t, newGateAuth(t, &gateAttestor{}), ociregistry.DefaultAttestationConfig())
	rec := serve(router, peerRequest(t, http.MethodGet, "/v2/", pusherID))
	requireOCIError(t, rec, http.StatusForbidden, "DENIED")
}

func TestAttestedGates_AttestedIs200WithSession(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())
	attest(t, router, auth)
}

func TestAttestedGates_SessionFromSameIdentityIs200(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())
	sid := attest(t, router, auth)

	req := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	req.Header.Set(HeaderRegistrySession, sid)
	rec := serve(router, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestAttestedGates_SessionFromOtherIdentityIs403(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())
	sid := attest(t, router, auth)

	req := peerRequest(t, http.MethodGet, "/v2/", otherID)
	req.Header.Set(HeaderRegistrySession, sid)
	requireOCIError(t, serve(router, req), http.StatusForbidden, "DENIED")
}

// readOnlyPolicy allows only reads: GET and HEAD.
type readOnlyPolicy struct{}

func (readOnlyPolicy) Evaluate(_ context.Context, _ string, input map[string]any) (*ociregistry.PolicyDecision, error) {
	if m, _ := input["method"].(string); m == http.MethodGet || m == http.MethodHead {
		return &ociregistry.PolicyDecision{Allow: true}, nil
	}
	return &ociregistry.PolicyDecision{Allow: false, Reason: "read-only"}, nil
}

// errOnWritePolicy allows reads and fails to evaluate anything else.
type errOnWritePolicy struct{}

func (errOnWritePolicy) Evaluate(_ context.Context, _ string, input map[string]any) (*ociregistry.PolicyDecision, error) {
	if m, _ := input["method"].(string); m == http.MethodGet || m == http.MethodHead {
		return &ociregistry.PolicyDecision{Allow: true}, nil
	}
	return nil, errors.New("policy engine down")
}

func TestAttestedGates_SessionReauthorizesEachRequest(t *testing.T) {
	auth, err := ociregistry.NewRegistryAuthHandler(&gateAttestor{}, readOnlyPolicy{}, &memSessions{})
	require.NoError(t, err)
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())
	sid := attest(t, router, auth)

	onSession := func(method, path, session string) *http.Request {
		req := peerRequest(t, method, path, pusherID)
		req.Header.Set(HeaderRegistrySession, session)
		return req
	}

	rec := serve(router, onSession(http.MethodGet, "/v2/_catalog", sid))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	requireOCIError(t, serve(router, onSession(http.MethodPut, "/v2/repo/manifests/latest", sid)), http.StatusForbidden, "DENIED")
	requireOCIError(t, serve(router, onSession(http.MethodDelete, "/v2/repo/manifests/latest", sid)), http.StatusForbidden, "DENIED")

	errAuth, err := ociregistry.NewRegistryAuthHandler(&gateAttestor{}, errOnWritePolicy{}, &memSessions{})
	require.NoError(t, err)
	errRouter := gateRouter(t, errAuth, ociregistry.DefaultAttestationConfig())
	errSID := attest(t, errRouter, errAuth)
	requireOCIError(t, serve(errRouter, onSession(http.MethodPut, "/v2/repo/manifests/latest", errSID)), http.StatusForbidden, "DENIED")
}

func TestAttestedGates_RefusalDetailIsNotLeaked(t *testing.T) {
	const sentinel = "policy engine down"

	// Identity-only gate: AuthorizeIdentity fails with the policy error.
	idRouter := gateRouter(t, newGateAuthWithPolicy(t, &gateAttestor{}, errOnWritePolicy{}),
		ociregistry.RegistryAttestationConfig{RequireAttestation: false})
	rec := serve(idRouter, peerRequest(t, http.MethodPut, "/v2/repo/manifests/latest", pusherID))
	requireOCIError(t, rec, http.StatusForbidden, "DENIED")
	require.NotContains(t, rec.Body.String(), sentinel)
	require.Contains(t, rec.Body.String(), "access denied")

	// Attested gate: Authorize on a session fails with the policy error.
	auth := newGateAuthWithPolicy(t, &gateAttestor{}, errOnWritePolicy{})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())
	sid := attest(t, router, auth)
	req := peerRequest(t, http.MethodPut, "/v2/repo/manifests/latest", pusherID)
	req.Header.Set(HeaderRegistrySession, sid)
	rec = serve(router, req)
	requireOCIError(t, rec, http.StatusForbidden, "DENIED")
	require.NotContains(t, rec.Body.String(), sentinel)
	require.Contains(t, rec.Body.String(), "access denied")

	// An unknown session gets a fixed reason, not the lookup error.
	req = peerRequest(t, http.MethodGet, "/v2/", pusherID)
	req.Header.Set(HeaderRegistrySession, "no-such-session")
	rec = serve(router, req)
	requireOCIError(t, rec, http.StatusForbidden, "DENIED")
	require.Contains(t, rec.Body.String(), "session is not valid")
	require.NotContains(t, rec.Body.String(), "no-such-session")
}

func TestAttestedGates_EvidenceForOtherIdentityIs403(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())

	req := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	req.Header.Set(ociregistry.HeaderAttestationEvidence, evidenceFor(t, auth, otherID))
	rec := serve(router, req)
	requireOCIError(t, rec, http.StatusForbidden, "DENIED")
	require.Empty(t, rec.Header().Get(HeaderRegistrySession))
}

func TestAttestedGates_ReplayedEvidenceIs403(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())
	evidence := evidenceFor(t, auth, pusherID)

	first := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	first.Header.Set(ociregistry.HeaderAttestationEvidence, evidence)
	require.Equal(t, http.StatusOK, serve(router, first).Code)

	second := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	second.Header.Set(ociregistry.HeaderAttestationEvidence, evidence)
	requireOCIError(t, serve(router, second), http.StatusForbidden, "DENIED")
}

func TestAttestedGates_AttestorFailureIs403(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{fail: true})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())

	req := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	req.Header.Set(ociregistry.HeaderAttestationEvidence, evidenceFor(t, auth, pusherID))
	rec := serve(router, req)
	requireOCIError(t, rec, http.StatusForbidden, "DENIED")
	require.Empty(t, rec.Header().Get(HeaderRegistrySession))
}

func TestAttestedGates_AttestationOffNeedsIdentityOnly(t *testing.T) {
	router := gateRouter(t, newGateAuth(t, &gateAttestor{}), ociregistry.RegistryAttestationConfig{RequireAttestation: false})

	rec := serve(router, peerRequest(t, http.MethodGet, "/v2/", pusherID))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = serve(router, httptest.NewRequest(http.MethodGet, "/v2/", nil))
	requireOCIError(t, rec, http.StatusUnauthorized, "UNAUTHORIZED")
}

func TestAttestedGates_AttestationOffPolicyDenyIs403(t *testing.T) {
	router := gateRouter(t, newGateAuthWithPolicy(t, &gateAttestor{}, denyPolicy{}),
		ociregistry.RegistryAttestationConfig{RequireAttestation: false})

	rec := serve(router, peerRequest(t, http.MethodGet, "/v2/", pusherID))
	requireOCIError(t, rec, http.StatusForbidden, "DENIED")

	rec = serve(router, httptest.NewRequest(http.MethodGet, "/v2/", nil))
	requireOCIError(t, rec, http.StatusUnauthorized, "UNAUTHORIZED")
}

func TestAttestedGates_RefusesMissingArguments(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})

	_, err := NewAttestedGates(nil, auth, ociregistry.DefaultAttestationConfig())
	var noIdentity *IdentityRequiredError
	require.ErrorAs(t, err, &noIdentity)

	_, err = NewAttestedGates(workloadIdentity(t), nil, ociregistry.DefaultAttestationConfig())
	var noHandler *AttestationHandlerRequiredError
	require.ErrorAs(t, err, &noHandler)

	_, err = NewAttestedGates(workloadIdentity(t), nil, ociregistry.RegistryAttestationConfig{RequireAttestation: false})
	require.ErrorAs(t, err, &noHandler)

	root := mux.NewRouter()
	require.ErrorAs(t, RegisterAttestationChallengeRoute(root, nil, auth), &noIdentity)
	require.ErrorAs(t, RegisterAttestationChallengeRoute(root, workloadIdentity(t), nil), &noHandler)
}

func TestAttestationChallengeRoute_IssuesNonceForIdentity(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())

	rec := serve(router, httptest.NewRequest(http.MethodPost, "/v2/_attestation/challenge", nil))
	requireOCIError(t, rec, http.StatusUnauthorized, "UNAUTHORIZED")

	rec = serve(router, peerRequest(t, http.MethodPost, "/v2/_attestation/challenge", pusherID))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Nonce string `json:"nonce"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	nonce, err := base64.StdEncoding.DecodeString(body.Nonce)
	require.NoError(t, err)
	require.NotEmpty(t, nonce)

	req := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	req.Header.Set(ociregistry.HeaderAttestationEvidence, encodeEvidence(t, pusherID, nonce))
	rec = serve(router, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotEmpty(t, rec.Header().Get(HeaderRegistrySession))
}

func TestAttestationChallengeRoute_TooManyOutstandingChallengesIs429(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	router := gateRouter(t, auth, ociregistry.DefaultAttestationConfig())

	// The per-client cap is 16 outstanding challenges.
	for i := 0; i < 16; i++ {
		rec := serve(router, peerRequest(t, http.MethodPost, "/v2/_attestation/challenge", pusherID))
		require.Equal(t, http.StatusOK, rec.Code, "challenge %d: %s", i, rec.Body.String())
	}
	rec := serve(router, peerRequest(t, http.MethodPost, "/v2/_attestation/challenge", pusherID))
	requireOCIError(t, rec, http.StatusTooManyRequests, "TOOMANYREQUESTS")

	rec = serve(router, peerRequest(t, http.MethodPost, "/v2/_attestation/challenge", otherID))
	require.Equal(t, http.StatusOK, rec.Code, "another identity still gets a challenge: %s", rec.Body.String())
}

func TestNewAttestedGates_RefusesPCRsTheAuthHandlerDoesNotEnforce(t *testing.T) {
	cfg := ociregistry.DefaultAttestationConfig()
	cfg.RequiredPCRs = map[int][]byte{0: bytes.Repeat([]byte{0x01}, 32)}

	_, err := NewAttestedGates(workloadIdentity(t), newGateAuth(t, &gateAttestor{}), cfg)
	var mismatch *ociregistry.AttestationRestrictionMismatchError
	require.True(t, errors.As(err, &mismatch), "err = %v", err)
	require.Equal(t, "required_pcrs", mismatch.Restriction)
}

func TestNewAttestedGates_RefusesAIKsTheAuthHandlerDoesNotEnforce(t *testing.T) {
	cfg := ociregistry.DefaultAttestationConfig()
	cfg.AllowedAIKs = []string{"some-fingerprint"}

	_, err := NewAttestedGates(workloadIdentity(t), newGateAuth(t, &gateAttestor{}), cfg)
	var mismatch *ociregistry.AttestationRestrictionMismatchError
	require.True(t, errors.As(err, &mismatch), "err = %v", err)
	require.Equal(t, "allowed_aiks", mismatch.Restriction)
}

// restrictedRegistryHandler composes the registry handler over an auth
// handler requiring pcrs, with the same PCRs in its attestation config.
func restrictedRegistryHandler(t *testing.T, pcrs map[int][]byte) (http.Handler, *ociregistry.RegistryAuthHandler) {
	t.Helper()
	auth, err := ociregistry.NewRegistryAuthHandler(&gateAttestor{}, allowPolicy{}, &memSessions{},
		ociregistry.WithRequiredPCRs(pcrs))
	require.NoError(t, err)
	cfg := ociregistry.DefaultAttestationConfig()
	cfg.RequiredPCRs = pcrs
	h, err := NewRegistryHandler(RegistryHandlerConfig{
		Backend:     newFakeOCIBackend(),
		Identity:    workloadIdentity(t),
		Auth:        auth,
		Attestation: &cfg,
	})
	require.NoError(t, err)
	return h, auth
}

func TestNewRegistryHandler_MismatchingQuoteDenied(t *testing.T) {
	h, auth := restrictedRegistryHandler(t, map[int][]byte{0: bytes.Repeat([]byte{0x01}, 32)})

	req := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	req.Header.Set(ociregistry.HeaderAttestationEvidence, evidenceFor(t, auth, pusherID))
	rec := serve(h, req)
	requireOCIError(t, rec, http.StatusForbidden, "DENIED")
	require.Empty(t, rec.Header().Get(HeaderRegistrySession))
}

func TestNewRegistryHandler_MatchingRestrictionsServe(t *testing.T) {
	h, auth := restrictedRegistryHandler(t, map[int][]byte{0: make([]byte, 32)})

	req := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	req.Header.Set(ociregistry.HeaderAttestationEvidence, evidenceFor(t, auth, pusherID))
	rec := serve(h, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// A restriction without RequireAttestation would never run, so both
// constructors refuse it; RequireAttestation:false alone still constructs
// (Codex round 13 P1, restrictions silently disable attestation).
func TestNewAttestedGates_RestrictionsWithoutRequireAttestationRefused(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	for name, cfg := range map[string]ociregistry.RegistryAttestationConfig{
		"required_pcrs":      {RequiredPCRs: map[int][]byte{0: make([]byte, 32)}},
		"allowed_aiks":       {AllowedAIKs: []string{"aik"}},
		"attestation_policy": {AttestationPolicy: "registry.access"},
	} {
		t.Run(name, func(t *testing.T) {
			var conflict *AttestationConfigConflictError
			_, err := NewAttestedGates(workloadIdentity(t), auth, cfg)
			require.ErrorAs(t, err, &conflict)
			require.Equal(t, name, conflict.Restriction)

			c := cfg
			_, err = NewRegistryHandler(RegistryHandlerConfig{
				Backend:     newFakeOCIBackend(),
				Identity:    workloadIdentity(t),
				Auth:        auth,
				Attestation: &c,
			})
			require.ErrorAs(t, err, &conflict)
		})
	}

	_, err := NewAttestedGates(workloadIdentity(t), auth, ociregistry.RegistryAttestationConfig{RequireAttestation: false})
	require.NoError(t, err)
}

// The gates refuse a config whose policy or lifetimes differ from the auth
// handler's, and construct when they match (Codex round 13 P1, the HTTP
// gates ignore the configured policy and lifetimes).
func TestNewAttestedGates_PolicyAndLifetimesMustMatchHandler(t *testing.T) {
	auth := newGateAuth(t, &gateAttestor{})
	for restriction, cfg := range map[string]ociregistry.RegistryAttestationConfig{
		"cache_session_duration":  {RequireAttestation: true, CacheSessionDuration: time.Minute},
		"nonce_validity_duration": {RequireAttestation: true, NonceValidityDuration: time.Second},
		"attestation_policy":      {RequireAttestation: true, AttestationPolicy: "other.policy"},
	} {
		var mismatch *ociregistry.AttestationRestrictionMismatchError
		_, err := NewAttestedGates(workloadIdentity(t), auth, cfg)
		require.ErrorAs(t, err, &mismatch, restriction)
		require.Equal(t, restriction, mismatch.Restriction)
	}

	_, err := NewAttestedGates(workloadIdentity(t), auth, ociregistry.RegistryAttestationConfig{
		RequireAttestation:    true,
		AttestationPolicy:     "registry.access",
		NonceValidityDuration: ociregistry.DefaultChallengeTTL,
		CacheSessionDuration:  ociregistry.DefaultSessionDuration,
	})
	require.NoError(t, err)
}

// The gates bound evidence age by QuoteMaxAge when it is shorter than the
// nonce validity, as Registry.IssueChallenge does: a handler whose
// challenges outlive QuoteMaxAge is refused, and evidence older than
// QuoteMaxAge is denied (Codex round 15 P1).
func TestAttestedGates_EvidenceOlderThanQuoteMaxAgeIs403(t *testing.T) {
	const maxAge = 200 * time.Millisecond
	cfg := ociregistry.DefaultAttestationConfig()
	cfg.QuoteMaxAge = maxAge

	var mismatch *ociregistry.AttestationRestrictionMismatchError
	_, err := NewAttestedGates(workloadIdentity(t), newGateAuth(t, &gateAttestor{}), cfg)
	require.ErrorAs(t, err, &mismatch)
	require.Equal(t, "quote_max_age", mismatch.Restriction)

	auth, err := ociregistry.NewRegistryAuthHandler(&gateAttestor{}, allowPolicy{}, &memSessions{},
		ociregistry.WithChallengeTTL(maxAge))
	require.NoError(t, err)
	router := gateRouter(t, auth, cfg)

	fresh := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	fresh.Header.Set(ociregistry.HeaderAttestationEvidence, evidenceFor(t, auth, pusherID))
	rec := serve(router, fresh)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	stale := peerRequest(t, http.MethodGet, "/v2/", pusherID)
	stale.Header.Set(ociregistry.HeaderAttestationEvidence, evidenceFor(t, auth, pusherID))
	time.Sleep(2 * maxAge)
	rec = serve(router, stale)
	requireOCIError(t, rec, http.StatusForbidden, "DENIED")
	require.Empty(t, rec.Header().Get(HeaderRegistrySession))
}
