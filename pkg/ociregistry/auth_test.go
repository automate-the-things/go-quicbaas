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

package ociregistry

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Mock implementations for testing

// nilCtx is a nil context.Context for the tests of nil-context handling.
var nilCtx context.Context

type mockAttestor struct {
	verifyFunc    func(ctx context.Context, quote, sig, aik []byte) (map[int][]byte, error)
	generateNonce func(ctx context.Context) ([]byte, error)
}

func (m *mockAttestor) VerifyQuote(ctx context.Context, quote, signature, aik, nonce []byte) (map[int][]byte, error) {
	if len(nonce) == 0 {
		return nil, errors.New("quote carries no nonce")
	}
	if m.verifyFunc != nil {
		return m.verifyFunc(ctx, quote, signature, aik)
	}
	return map[int][]byte{
		0: {0x00, 0x01, 0x02, 0x03},
		7: {0x07, 0x08, 0x09, 0x0a},
	}, nil
}

func (m *mockAttestor) GenerateNonce(ctx context.Context) ([]byte, error) {
	if m.generateNonce != nil {
		return m.generateNonce(ctx)
	}
	return []byte("test-nonce-12345"), nil
}

type mockPolicyEngine struct {
	evaluateFunc func(ctx context.Context, policy string, input map[string]any) (*PolicyDecision, error)
}

func (m *mockPolicyEngine) Evaluate(ctx context.Context, policy string, input map[string]any) (*PolicyDecision, error) {
	if m.evaluateFunc != nil {
		return m.evaluateFunc(ctx, policy, input)
	}
	return &PolicyDecision{
		Allow:       true,
		Permissions: []string{"pull", "push"},
	}, nil
}

type mockQuicBaaSClient struct {
	mu     sync.RWMutex
	data   map[string][]byte
	putErr error
	getErr error
	delErr error
}

func newMockQuicBaaSClient() *mockQuicBaaSClient {
	return &mockQuicBaaSClient{
		data: make(map[string][]byte),
	}
}

func (m *mockQuicBaaSClient) Put(ctx context.Context, entityType, key string, value []byte, ttl time.Duration) error {
	if m.putErr != nil {
		return m.putErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[entityType+":"+key] = value
	return nil
}

func (m *mockQuicBaaSClient) Get(ctx context.Context, entityType, key string) ([]byte, bool, error) {
	if m.getErr != nil {
		return nil, false, m.getErr
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	value, ok := m.data[entityType+":"+key]
	return value, ok, nil
}

func (m *mockQuicBaaSClient) Delete(ctx context.Context, entityType, key string) error {
	if m.delErr != nil {
		return m.delErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, entityType+":"+key)
	return nil
}

// Helper to create valid attestation evidence.
func createTestEvidence(t *testing.T, h *RegistryAuthHandler, clientID string) string {
	t.Helper()
	nonce, err := h.IssueChallenge(clientID)
	if err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	evidence := AttestationEvidence{
		Quote:     []byte("test-quote-data"),
		Signature: []byte("test-signature"),
		AIK:       []byte("test-aik-public-key-bytes"),
		ClientID:  clientID,
		PCRs: map[int][]byte{
			0: {0x00, 0x01, 0x02, 0x03},
			7: {0x07, 0x08, 0x09, 0x0a},
		},
		Nonce:     nonce,
		Timestamp: time.Now().UTC(),
	}
	data, err := json.Marshal(evidence)
	if err != nil {
		t.Fatalf("failed to marshal evidence: %v", err)
	}
	return base64.StdEncoding.EncodeToString(data)
}

// Tests for NewRegistryAuthHandler

func TestNewRegistryAuthHandler_Success(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, err := NewRegistryAuthHandler(attestor, policy, db)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if handler == nil {
		t.Fatal("expected handler to be non-nil")
	}
	if handler.sessionDuration != DefaultSessionDuration {
		t.Errorf("expected default session duration %v, got %v", DefaultSessionDuration, handler.sessionDuration)
	}
}

func TestNewRegistryAuthHandler_WithOptions(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	customDuration := 2 * time.Hour
	requiredPCRs := map[int][]byte{
		0: {0x00, 0x01, 0x02, 0x03},
	}
	allowedAIKs := []string{"aik1", "aik2"}

	handler, err := NewRegistryAuthHandler(
		attestor, policy, db,
		WithSessionDuration(customDuration),
		WithRequiredPCRs(requiredPCRs),
		WithAllowedAIKs(allowedAIKs),
		WithPolicyName("custom.policy"),
	)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if handler.sessionDuration != customDuration {
		t.Errorf("expected session duration %v, got %v", customDuration, handler.sessionDuration)
	}
	if handler.policyName != "custom.policy" {
		t.Errorf("expected policy name 'custom.policy', got %s", handler.policyName)
	}
	if len(handler.allowedAIKs) != 2 {
		t.Errorf("expected 2 allowed AIKs, got %d", len(handler.allowedAIKs))
	}
}

func TestNewRegistryAuthHandler_NilAttestor(t *testing.T) {
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	_, err := NewRegistryAuthHandler(nil, policy, db)
	if err == nil {
		t.Fatal("expected error for nil attestor")
	}
	var nilErr NilClientError
	if !errors.As(err, &nilErr) {
		t.Errorf("expected NilClientError, got %T", err)
	}
}

func TestNewRegistryAuthHandler_NilPolicyEngine(t *testing.T) {
	attestor := &mockAttestor{}
	db := newMockQuicBaaSClient()

	_, err := NewRegistryAuthHandler(attestor, nil, db)
	if err == nil {
		t.Fatal("expected error for nil policy engine")
	}
	var nilErr NilClientError
	if !errors.As(err, &nilErr) {
		t.Errorf("expected NilClientError, got %T", err)
	}
}

func TestNewRegistryAuthHandler_NilQuicBaaS(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}

	_, err := NewRegistryAuthHandler(attestor, policy, nil)
	if err == nil {
		t.Fatal("expected error for nil QuicBaaS")
	}
	var nilErr NilClientError
	if !errors.As(err, &nilErr) {
		t.Errorf("expected NilClientError, got %T", err)
	}
}

// Tests for Authenticate

func TestAuthenticate_Success(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, err := NewRegistryAuthHandler(attestor, policy, db)
	if err != nil {
		t.Fatalf("failed to create handler: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, createTestEvidence(t, handler, "test-client-1"))

	ctx := context.Background()
	session, err := handler.Authenticate(ctx, req)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if session == nil {
		t.Fatal("expected session to be non-nil")
	}
	if session.ClientID != "test-client-1" {
		t.Errorf("expected client ID 'test-client-1', got %s", session.ClientID)
	}
	if session.SessionID == "" {
		t.Error("expected session ID to be non-empty")
	}
	if !session.IsValid() {
		t.Error("expected session to be valid")
	}
}

// TestAuthenticate_ReplayRefused proves a captured quote cannot be presented
// twice, that a nonce the handler never issued is refused, and that a nonce
// issued to one client does not admit another.
func TestAuthenticate_ReplayRefused(t *testing.T) {
	handler, err := NewRegistryAuthHandler(&mockAttestor{}, &mockPolicyEngine{}, newMockQuicBaaSClient())
	if err != nil {
		t.Fatalf("failed to create handler: %v", err)
	}
	ctx := context.Background()
	authWith := func(header string) error {
		req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
		req.Header.Set(HeaderAttestationEvidence, header)
		_, err := handler.Authenticate(ctx, req)
		return err
	}

	captured := createTestEvidence(t, handler, "client-a")
	if err := authWith(captured); err != nil {
		t.Fatalf("first presentation refused: %v", err)
	}
	var quoteErr InvalidQuoteError
	if err := authWith(captured); !errors.As(err, &quoteErr) {
		t.Fatalf("replayed evidence: got %v, want InvalidQuoteError", err)
	}

	forged := func(clientID string, nonce []byte) string {
		data, err := json.Marshal(AttestationEvidence{
			Quote: []byte("q"), Signature: []byte("s"), AIK: []byte("aik"),
			ClientID: clientID, Nonce: nonce, Timestamp: time.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("marshal evidence: %v", err)
		}
		return base64.StdEncoding.EncodeToString(data)
	}
	if err := authWith(forged("client-a", []byte("never-issued"))); !errors.As(err, &quoteErr) {
		t.Fatalf("unissued nonce: got %v, want InvalidQuoteError", err)
	}
	if err := authWith(forged("client-a", nil)); !errors.As(err, &quoteErr) {
		t.Fatalf("missing nonce: got %v, want InvalidQuoteError", err)
	}
	nonceB, err := handler.IssueChallenge("client-b")
	if err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	if err := authWith(forged("client-a", nonceB)); !errors.As(err, &quoteErr) {
		t.Fatalf("another client's nonce: got %v, want InvalidQuoteError", err)
	}

	expiring, err := NewRegistryAuthHandler(&mockAttestor{}, &mockPolicyEngine{}, newMockQuicBaaSClient(),
		WithChallengeTTL(-time.Second))
	if err != nil {
		t.Fatalf("failed to create handler: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, createTestEvidence(t, expiring, "client-a"))
	if _, err := expiring.Authenticate(ctx, req); !errors.As(err, &quoteErr) {
		t.Fatalf("expired nonce: got %v, want InvalidQuoteError", err)
	}
}

// aikPrefixPair returns two AIKs that share their first 16 bytes.
func aikPrefixPair() ([]byte, []byte) {
	prefix := []byte("0123456789abcdef")
	keyA := append(append([]byte{}, prefix...), []byte("key-a-tail")...)
	keyB := append(append([]byte{}, prefix...), []byte("key-b-tail")...)
	return keyA, keyB
}

func TestComputeAIKFingerprint_HashesWholeKey(t *testing.T) {
	keyA, keyB := aikPrefixPair()
	fa := computeAIKFingerprint(keyA)
	fb := computeAIKFingerprint(keyB)
	if fa == fb {
		t.Fatalf("keys with a shared prefix got the same fingerprint %s", fa)
	}
	for _, f := range []string{fa, fb} {
		if len(f) != 64 {
			t.Errorf("fingerprint %q is %d characters, want 64", f, len(f))
		}
		if _, err := hex.DecodeString(f); err != nil {
			t.Errorf("fingerprint %q is not hex: %v", f, err)
		}
	}
}

func TestAuthenticate_AIKPrefixCollisionRejected(t *testing.T) {
	keyA, keyB := aikPrefixPair()
	handler, err := NewRegistryAuthHandler(&mockAttestor{}, &mockPolicyEngine{}, newMockQuicBaaSClient(),
		WithAllowedAIKs([]string{computeAIKFingerprint(keyA)}))
	if err != nil {
		t.Fatalf("failed to create handler: %v", err)
	}

	evidence := AttestationEvidence{
		Quote:     []byte("quote"),
		Signature: []byte("sig"),
		AIK:       keyB,
		ClientID:  "client",
		Timestamp: time.Now().UTC(),
	}
	if evidence.Nonce, err = handler.IssueChallenge("client"); err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	data, err := json.Marshal(evidence)
	if err != nil {
		t.Fatalf("marshal evidence: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, base64.StdEncoding.EncodeToString(data))

	_, err = handler.Authenticate(context.Background(), req)
	var notAllowed AIKNotAllowedError
	if !errors.As(err, &notAllowed) {
		t.Fatalf("expected AIKNotAllowedError, got %v", err)
	}

	evidence.AIK = keyA
	if evidence.Nonce, err = handler.IssueChallenge("client"); err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	data, err = json.Marshal(evidence)
	if err != nil {
		t.Fatalf("marshal evidence: %v", err)
	}
	req.Header.Set(HeaderAttestationEvidence, base64.StdEncoding.EncodeToString(data))
	if _, err := handler.Authenticate(context.Background(), req); err != nil {
		t.Fatalf("allowed AIK rejected: %v", err)
	}
}

func TestAuthenticate_NilContext(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)

	_, err := handler.Authenticate(nilCtx, req)
	if err == nil {
		t.Fatal("expected error for nil context")
	}
	var nilCtxErr NilContextError
	if !errors.As(err, &nilCtxErr) {
		t.Errorf("expected NilContextError, got %T", err)
	}
}

func TestAuthenticate_NilRequest(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	ctx := context.Background()
	_, err := handler.Authenticate(ctx, nil)
	if err == nil {
		t.Fatal("expected error for nil request")
	}
	var attestErr AttestationRequiredError
	if !errors.As(err, &attestErr) {
		t.Errorf("expected AttestationRequiredError, got %T", err)
	}
}

func TestAuthenticate_MissingHeader(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	// No attestation header

	ctx := context.Background()
	_, err := handler.Authenticate(ctx, req)
	if err == nil {
		t.Fatal("expected error for missing header")
	}
	var attestErr AttestationRequiredError
	if !errors.As(err, &attestErr) {
		t.Errorf("expected AttestationRequiredError, got %T", err)
	}
}

func TestAuthenticate_InvalidBase64(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, "not-valid-base64!!!")

	ctx := context.Background()
	_, err := handler.Authenticate(ctx, req)
	if err == nil {
		t.Fatal("expected error for invalid base64")
	}
	var attestErr AttestationFailedError
	if !errors.As(err, &attestErr) {
		t.Errorf("expected AttestationFailedError, got %T", err)
	}
}

func TestAuthenticate_InvalidJSON(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, base64.StdEncoding.EncodeToString([]byte("not json")))

	ctx := context.Background()
	_, err := handler.Authenticate(ctx, req)
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	var attestErr AttestationFailedError
	if !errors.As(err, &attestErr) {
		t.Errorf("expected AttestationFailedError, got %T", err)
	}
}

func TestAuthenticate_MissingQuote(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	evidence := AttestationEvidence{
		// Quote is empty
		Signature: []byte("sig"),
		AIK:       []byte("aik"),
		ClientID:  "client",
	}
	data, _ := json.Marshal(evidence)

	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, base64.StdEncoding.EncodeToString(data))

	ctx := context.Background()
	_, err := handler.Authenticate(ctx, req)
	if err == nil {
		t.Fatal("expected error for missing quote")
	}
	var attestErr AttestationFailedError
	if !errors.As(err, &attestErr) {
		t.Errorf("expected AttestationFailedError, got %T", err)
	}
}

func TestAuthenticate_QuoteVerificationFailed(t *testing.T) {
	attestor := &mockAttestor{
		verifyFunc: func(ctx context.Context, quote, sig, aik []byte) (map[int][]byte, error) {
			return nil, errors.New("verification failed")
		},
	}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, createTestEvidence(t, handler, "test-client"))

	ctx := context.Background()
	_, err := handler.Authenticate(ctx, req)
	if err == nil {
		t.Fatal("expected error for quote verification failure")
	}
	var quoteErr InvalidQuoteError
	if !errors.As(err, &quoteErr) {
		t.Errorf("expected InvalidQuoteError, got %T", err)
	}
}

func TestAuthenticate_PolicyDenied(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{
		evaluateFunc: func(ctx context.Context, policy string, input map[string]any) (*PolicyDecision, error) {
			return &PolicyDecision{
				Allow:  false,
				Reason: "client not authorized",
			}, nil
		},
	}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, createTestEvidence(t, handler, "test-client"))

	ctx := context.Background()
	_, err := handler.Authenticate(ctx, req)
	if err == nil {
		t.Fatal("expected error for policy denial")
	}
	var accessErr AccessDeniedError
	if !errors.As(err, &accessErr) {
		t.Errorf("expected AccessDeniedError, got %T", err)
	}
}

func TestAuthenticate_PCRMismatch(t *testing.T) {
	attestor := &mockAttestor{
		verifyFunc: func(ctx context.Context, quote, sig, aik []byte) (map[int][]byte, error) {
			return map[int][]byte{
				0: {0xFF, 0xFF, 0xFF, 0xFF}, // Wrong value
			}, nil
		},
	}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	requiredPCRs := map[int][]byte{
		0: {0x00, 0x01, 0x02, 0x03},
	}

	handler, _ := NewRegistryAuthHandler(attestor, policy, db, WithRequiredPCRs(requiredPCRs))

	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, createTestEvidence(t, handler, "test-client"))

	ctx := context.Background()
	_, err := handler.Authenticate(ctx, req)
	if err == nil {
		t.Fatal("expected error for PCR mismatch")
	}
	var pcrErr PCRMismatchError
	if !errors.As(err, &pcrErr) {
		t.Errorf("expected PCRMismatchError, got %T", err)
	}
}

// Tests for ValidateSession

func TestValidateSession_Success(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	// First authenticate to create a session
	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, createTestEvidence(t, handler, "test-client"))

	ctx := context.Background()
	session, err := handler.Authenticate(ctx, req)
	if err != nil {
		t.Fatalf("failed to authenticate: %v", err)
	}

	// Validate the session
	err = handler.ValidateSession(ctx, session)
	if err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
}

func TestValidateSession_NilContext(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	session := &RegistrySession{
		SessionID:  "test-session",
		ClientID:   "test-client",
		ValidFrom:  time.Now(),
		ValidUntil: time.Now().Add(time.Hour),
	}

	err := handler.ValidateSession(nilCtx, session)
	if err == nil {
		t.Fatal("expected error for nil context")
	}
}

func TestValidateSession_NilSession(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	ctx := context.Background()
	err := handler.ValidateSession(ctx, nil)
	if err == nil {
		t.Fatal("expected error for nil session")
	}
	var sessionErr InvalidSessionError
	if !errors.As(err, &sessionErr) {
		t.Errorf("expected InvalidSessionError, got %T", err)
	}
}

func TestValidateSession_Expired(t *testing.T) {
	attestor := &mockAttestor{}
	policy := &mockPolicyEngine{}
	db := newMockQuicBaaSClient()

	handler, _ := NewRegistryAuthHandler(attestor, policy, db)

	session := &RegistrySession{
		SessionID:  "test-session",
		ClientID:   "test-client",
		ValidFrom:  time.Now().Add(-2 * time.Hour),
		ValidUntil: time.Now().Add(-1 * time.Hour), // Already expired
	}

	ctx := context.Background()
	err := handler.ValidateSession(ctx, session)
	if err == nil {
		t.Fatal("expected error for expired session")
	}
	var expiredErr SessionExpiredError
	if !errors.As(err, &expiredErr) {
		t.Errorf("expected SessionExpiredError, got %T", err)
	}
}

// Tests for SessionManager

func TestSessionManager_Store_Success(t *testing.T) {
	db := newMockQuicBaaSClient()
	mgr := NewSessionManager(db, time.Hour)

	session := &RegistrySession{
		SessionID:  "test-session-123",
		ClientID:   "test-client",
		ValidFrom:  time.Now(),
		ValidUntil: time.Now().Add(time.Hour),
	}

	ctx := context.Background()
	err := mgr.Store(ctx, session)
	if err != nil {
		t.Errorf("expected no error, got: %v", err)
	}

	// Verify session was stored
	stored, err := mgr.Get(ctx, session.SessionID)
	if err != nil {
		t.Errorf("failed to get stored session: %v", err)
	}
	if stored.ClientID != session.ClientID {
		t.Errorf("expected client ID %s, got %s", session.ClientID, stored.ClientID)
	}
}

func TestSessionManager_Store_NilContext(t *testing.T) {
	db := newMockQuicBaaSClient()
	mgr := NewSessionManager(db, time.Hour)

	session := &RegistrySession{
		SessionID: "test-session",
	}

	err := mgr.Store(nilCtx, session)
	if err == nil {
		t.Fatal("expected error for nil context")
	}
}

func TestSessionManager_Store_NilSession(t *testing.T) {
	db := newMockQuicBaaSClient()
	mgr := NewSessionManager(db, time.Hour)

	ctx := context.Background()
	err := mgr.Store(ctx, nil)
	if err == nil {
		t.Fatal("expected error for nil session")
	}
}

func TestSessionManager_Store_EmptySessionID(t *testing.T) {
	db := newMockQuicBaaSClient()
	mgr := NewSessionManager(db, time.Hour)

	session := &RegistrySession{
		SessionID: "",
		ClientID:  "test-client",
	}

	ctx := context.Background()
	err := mgr.Store(ctx, session)
	if err == nil {
		t.Fatal("expected error for empty session ID")
	}
}

func TestSessionManager_Get_NotFound(t *testing.T) {
	db := newMockQuicBaaSClient()
	mgr := NewSessionManager(db, time.Hour)

	ctx := context.Background()
	_, err := mgr.Get(ctx, "nonexistent-session")
	if err == nil {
		t.Fatal("expected error for nonexistent session")
	}
	var notFoundErr SessionNotFoundError
	if !errors.As(err, &notFoundErr) {
		t.Errorf("expected SessionNotFoundError, got %T", err)
	}
}

func TestSessionManager_Get_FromCache(t *testing.T) {
	db := newMockQuicBaaSClient()
	mgr := NewSessionManager(db, time.Hour)

	session := &RegistrySession{
		SessionID:  "cached-session",
		ClientID:   "test-client",
		ValidFrom:  time.Now(),
		ValidUntil: time.Now().Add(time.Hour),
	}

	ctx := context.Background()
	_ = mgr.Store(ctx, session)

	// Get should return from cache
	retrieved, err := mgr.Get(ctx, session.SessionID)
	if err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if retrieved.ClientID != session.ClientID {
		t.Errorf("expected client ID %s, got %s", session.ClientID, retrieved.ClientID)
	}
}

// TestSessionManager_InvalidateReachesOtherManagers: two handlers share one
// session store. A session revoked through one must stop working on the
// other at once, even after the other has already served it.
func TestSessionManager_InvalidateReachesOtherManagers(t *testing.T) {
	db := newMockQuicBaaSClient()
	a := NewSessionManager(db, time.Hour)
	b := NewSessionManager(db, time.Hour)
	ctx := context.Background()

	session := &RegistrySession{
		SessionID:  "shared-session",
		ClientID:   "test-client",
		ValidFrom:  time.Now(),
		ValidUntil: time.Now().Add(time.Hour),
	}
	if err := a.Store(ctx, session); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if _, err := b.Get(ctx, session.SessionID); err != nil {
		t.Fatalf("B Get before invalidation: %v", err)
	}
	if err := a.Invalidate(ctx, session.SessionID); err != nil {
		t.Fatalf("Invalidate: %v", err)
	}
	if _, err := b.Get(ctx, session.SessionID); !errors.As(err, &SessionNotFoundError{}) {
		t.Fatalf("B Get after invalidation error = %v, want SessionNotFoundError", err)
	}
	if _, ok := b.cache.Load(session.SessionID); ok {
		t.Error("B kept the revoked session in its cache")
	}
}

// TestSessionManager_StoreLeavesCacheEmpty: issuing sessions must not grow
// the handler's local cache, which nothing consults for authorization.
func TestSessionManager_StoreLeavesCacheEmpty(t *testing.T) {
	mgr := NewSessionManager(newMockQuicBaaSClient(), time.Hour)
	ctx := context.Background()
	for i := 0; i < 50; i++ {
		session := &RegistrySession{
			SessionID:  "issued-" + strconv.Itoa(i),
			ValidFrom:  time.Now(),
			ValidUntil: time.Now().Add(time.Hour),
		}
		if err := mgr.Store(ctx, session); err != nil {
			t.Fatalf("Store %d: %v", i, err)
		}
	}
	n := 0
	mgr.cache.Range(func(_, _ any) bool { n++; return true })
	if n != 0 {
		t.Fatalf("cache holds %d sessions after Store, want 0", n)
	}
}

func TestSessionManager_Delete_Success(t *testing.T) {
	db := newMockQuicBaaSClient()
	mgr := NewSessionManager(db, time.Hour)

	session := &RegistrySession{
		SessionID:  "to-delete-session",
		ClientID:   "test-client",
		ValidFrom:  time.Now(),
		ValidUntil: time.Now().Add(time.Hour),
	}

	ctx := context.Background()
	_ = mgr.Store(ctx, session)

	err := mgr.Delete(ctx, session.SessionID)
	if err != nil {
		t.Errorf("expected no error, got: %v", err)
	}

	// Verify session was deleted
	_, err = mgr.Get(ctx, session.SessionID)
	if err == nil {
		t.Error("expected error for deleted session")
	}
}

func TestSessionManager_CleanExpired(t *testing.T) {
	db := newMockQuicBaaSClient()
	mgr := NewSessionManager(db, time.Hour)

	// Store an expired session in cache directly
	expiredSession := &RegistrySession{
		SessionID:  "expired-session",
		ClientID:   "test-client",
		ValidFrom:  time.Now().Add(-2 * time.Hour),
		ValidUntil: time.Now().Add(-1 * time.Hour),
	}
	mgr.cache.Store(expiredSession.SessionID, expiredSession)

	// Store a valid session
	validSession := &RegistrySession{
		SessionID:  "valid-session",
		ClientID:   "test-client",
		ValidFrom:  time.Now(),
		ValidUntil: time.Now().Add(time.Hour),
	}
	mgr.cache.Store(validSession.SessionID, validSession)

	// Clean expired sessions
	mgr.CleanExpired()

	// Expired session should be removed from cache
	if _, ok := mgr.cache.Load(expiredSession.SessionID); ok {
		t.Error("expected expired session to be removed from cache")
	}

	// Valid session should still be in cache
	if _, ok := mgr.cache.Load(validSession.SessionID); !ok {
		t.Error("expected valid session to remain in cache")
	}
}

func TestSessionManager_Close(t *testing.T) {
	db := newMockQuicBaaSClient()
	mgr := NewSessionManager(db, time.Hour)

	// Store a session
	session := &RegistrySession{
		SessionID:  "test-session",
		ClientID:   "test-client",
		ValidFrom:  time.Now(),
		ValidUntil: time.Now().Add(time.Hour),
	}
	mgr.cache.Store(session.SessionID, session)

	err := mgr.Close()
	if err != nil {
		t.Errorf("expected no error, got: %v", err)
	}

	// Cache should be cleared
	count := 0
	mgr.cache.Range(func(k, v any) bool {
		count++
		return true
	})
	if count != 0 {
		t.Errorf("expected cache to be empty, got %d items", count)
	}
}

// Tests for RegistrySession

func TestRegistrySession_IsValid(t *testing.T) {
	tests := []struct {
		name     string
		session  RegistrySession
		expected bool
	}{
		{
			name: "valid session",
			session: RegistrySession{
				ValidFrom:  time.Now().Add(-time.Minute),
				ValidUntil: time.Now().Add(time.Hour),
			},
			expected: true,
		},
		{
			name: "expired session",
			session: RegistrySession{
				ValidFrom:  time.Now().Add(-2 * time.Hour),
				ValidUntil: time.Now().Add(-time.Hour),
			},
			expected: false,
		},
		{
			name: "not yet valid",
			session: RegistrySession{
				ValidFrom:  time.Now().Add(time.Hour),
				ValidUntil: time.Now().Add(2 * time.Hour),
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.session.IsValid()
			if result != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestRegistrySession_RemainingTime(t *testing.T) {
	// Valid session with time remaining
	validSession := RegistrySession{
		ValidFrom:  time.Now(),
		ValidUntil: time.Now().Add(time.Hour),
	}
	remaining := validSession.RemainingTime()
	if remaining <= 0 || remaining > time.Hour {
		t.Errorf("expected remaining time between 0 and 1 hour, got %v", remaining)
	}

	// Expired session
	expiredSession := RegistrySession{
		ValidFrom:  time.Now().Add(-2 * time.Hour),
		ValidUntil: time.Now().Add(-time.Hour),
	}
	remaining = expiredSession.RemainingTime()
	if remaining != 0 {
		t.Errorf("expected 0 remaining time for expired session, got %v", remaining)
	}
}

// Tests for helper functions

func TestGenerateSessionID(t *testing.T) {
	id1 := generateSessionID()
	id2 := generateSessionID()

	if id1 == "" {
		t.Error("expected non-empty session ID")
	}
	if id1 == id2 {
		t.Error("expected unique session IDs")
	}
	if len(id1) != sessionIDLength*2 { // hex encoding doubles length
		t.Errorf("expected session ID length %d, got %d", sessionIDLength*2, len(id1))
	}
}

func TestAuthBytesEqual(t *testing.T) {
	tests := []struct {
		name     string
		a        []byte
		b        []byte
		expected bool
	}{
		{
			name:     "equal slices",
			a:        []byte{0x01, 0x02, 0x03},
			b:        []byte{0x01, 0x02, 0x03},
			expected: true,
		},
		{
			name:     "different slices",
			a:        []byte{0x01, 0x02, 0x03},
			b:        []byte{0x01, 0x02, 0x04},
			expected: false,
		},
		{
			name:     "different lengths",
			a:        []byte{0x01, 0x02},
			b:        []byte{0x01, 0x02, 0x03},
			expected: false,
		},
		{
			name:     "empty slices",
			a:        []byte{},
			b:        []byte{},
			expected: true,
		},
		{
			name:     "nil slices",
			a:        nil,
			b:        nil,
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := bytesEqual(tt.a, tt.b)
			if result != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}
