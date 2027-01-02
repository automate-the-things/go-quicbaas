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

package iam

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/webauthnstores"
)

// =============================================================================
// Test doubles
// =============================================================================

// fakeUserAuthFactorClient records AddAuthFactor calls and lets a test inject a
// failure. Every other method of the qrdb UserAuthFactorClient surface is
// unreachable from the write-through and fails loudly if that changes.
type fakeUserAuthFactorClient struct {
	// mu guards added and attested. The write-through is driven from several
	// goroutines by the concurrent-save tests, and the recorder path reaches
	// this fake directly (recorderOf), not through the serializing client
	// wrapper, so the fake itself must be safe to record into concurrently.
	mu       sync.Mutex
	added    []*qrdbtransport.AuthFactorAddRequest
	attested []qrdbsdk.VerifiedAttestation
	addErr   error
	addResp  *qrdbtransport.AuthFactorAddResponse
	// listResp and listErr answer ListAuthFactors; with both unset the call
	// is unexpected. removed records the factor ids RemoveAuthFactor was
	// asked to revoke, which is only expected once a listing is configured.
	listResp *qrdbtransport.AuthFactorListResponse
	listErr  error
	removed  []string
	// firstAddOnly makes every enrollment after the first fail as already
	// enrolled, the way the factor store answers the loser of a race on one
	// credential ID.
	firstAddOnly bool
}

// addedRequests returns a snapshot of every AddAuthFactor request recorded.
func (f *fakeUserAuthFactorClient) addedRequests() []*qrdbtransport.AuthFactorAddRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*qrdbtransport.AuthFactorAddRequest(nil), f.added...)
}

// attestedRecords returns a snapshot of every attestation recorded.
func (f *fakeUserAuthFactorClient) attestedRecords() []qrdbsdk.VerifiedAttestation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]qrdbsdk.VerifiedAttestation(nil), f.attested...)
}

// recordAttested appends one attestation under the lock. It is the one
// write path for attested, shared with fakes that embed this one and route
// their recorder through their own AddAuthFactor.
func (f *fakeUserAuthFactorClient) recordAttested(attestation qrdbsdk.VerifiedAttestation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attested = append(f.attested, attestation)
}

func (f *fakeUserAuthFactorClient) AddAuthFactor(_ context.Context, req *qrdbtransport.AuthFactorAddRequest) (*qrdbtransport.AuthFactorAddResponse, error) {
	f.mu.Lock()
	f.added = append(f.added, req)
	enrolledBefore := len(f.added) > 1
	f.mu.Unlock()
	if f.firstAddOnly && enrolledBefore {
		return nil, &qrdbtransport.FactorAlreadyEnrolledError{Type: qrdbtransport.FactorTypeFIDO2, FactorID: "factor-1"}
	}
	if f.addErr != nil {
		return nil, f.addErr
	}
	if f.addResp != nil {
		return f.addResp, nil
	}
	return &qrdbtransport.AuthFactorAddResponse{
		Factor: qrdbtransport.AuthFactorRecord{ID: "factor-1", Type: req.Type},
	}, nil
}

// attestedAddRequest renders an AddAttested call as the AuthFactorAddRequest
// the production service would have persisted: the factor plus the reserved
// attest_* keys written by the store from what the ceremony proved. Fakes
// that override AddAuthFactor call this and then their own AddAuthFactor, so
// assertions on what they stored read exactly what qrdb would have kept.
func attestedAddRequest(userID uint64, factor *qrdbsdk.AuthFactor, attestation qrdbsdk.VerifiedAttestation) *qrdbtransport.AuthFactorAddRequest {
	meta := make(map[string]string, len(factor.Metadata)+2)
	for k, v := range factor.Metadata {
		meta[k] = v
	}
	meta[qrdbsdk.MetadataAttestLevel] = string(attestation.Level)
	if attestation.AAGUID != "" {
		meta[qrdbsdk.MetadataAttestAAGUID] = attestation.AAGUID
	}
	return &qrdbtransport.AuthFactorAddRequest{
		UserID:     userID,
		Type:       string(factor.Type),
		Label:      factor.Label,
		Credential: factor.Credential,
		Metadata:   meta,
		CreatedBy:  factor.CreatedBy,
	}
}

// AddAttested is the recorder half of the fake.
func (f *fakeUserAuthFactorClient) AddAttested(ctx context.Context, userID uint64, factor *qrdbsdk.AuthFactor, attestation qrdbsdk.VerifiedAttestation) error {
	if !attestation.Level.Valid() {
		return &qrdbsdk.InvalidAttestationError{Level: attestation.Level}
	}
	f.recordAttested(attestation)
	_, err := f.AddAuthFactor(ctx, attestedAddRequest(userID, factor, attestation))
	return err
}

// RotateAttested is AddAttested's rotation counterpart; the write-through
// never rotates, so reaching it is a test failure.
func (f *fakeUserAuthFactorClient) RotateAttested(context.Context, string, *qrdbsdk.AuthFactor, qrdbsdk.VerifiedAttestation) error {
	return errors.New("RotateAttested not expected")
}

// recorderOf resolves the attestation recorder a test injects: the same fake
// the write-through's client is, when it records, so one object sees both
// the factor and its proof. A client that cannot record yields a resolver
// that answers nil, which is the production fail-closed path.
func recorderOf(factors qrdbtransport.UserAuthFactorClient) AttestationRecorderResolver {
	recorder, ok := factors.(qrdbsdk.AttestationRecorder)
	if !ok {
		return func() qrdbsdk.AttestationRecorder { return nil }
	}
	return func() qrdbsdk.AttestationRecorder { return recorder }
}

func (f *fakeUserAuthFactorClient) ListAuthFactors(context.Context, *qrdbtransport.AuthFactorListRequest) (*qrdbtransport.AuthFactorListResponse, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if f.listResp != nil {
		return f.listResp, nil
	}
	return nil, errors.New("ListAuthFactors not expected")
}

func (f *fakeUserAuthFactorClient) GetAuthFactor(context.Context, *qrdbtransport.AuthFactorGetRequest) (*qrdbtransport.AuthFactorGetResponse, error) {
	return nil, errors.New("GetAuthFactor not expected")
}

func (f *fakeUserAuthFactorClient) RemoveAuthFactor(_ context.Context, req *qrdbtransport.AuthFactorRemoveRequest) (*qrdbtransport.AuthFactorRemoveResponse, error) {
	if f.listResp != nil {
		f.mu.Lock()
		f.removed = append(f.removed, req.FactorID)
		f.mu.Unlock()
		return &qrdbtransport.AuthFactorRemoveResponse{}, nil
	}
	return nil, errors.New("RemoveAuthFactor not expected")
}

func (f *fakeUserAuthFactorClient) DeleteAuthFactor(context.Context, *qrdbtransport.AuthFactorDeleteRequest) (*qrdbtransport.AuthFactorDeleteResponse, error) {
	return nil, errors.New("DeleteAuthFactor not expected")
}

func (f *fakeUserAuthFactorClient) RotateAuthFactor(context.Context, *qrdbtransport.AuthFactorRotateRequest) (*qrdbtransport.AuthFactorRotateResponse, error) {
	return nil, errors.New("RotateAuthFactor not expected")
}

func (f *fakeUserAuthFactorClient) RelabelAuthFactor(context.Context, *qrdbtransport.AuthFactorRelabelRequest) (*qrdbtransport.AuthFactorRelabelResponse, error) {
	return nil, errors.New("RelabelAuthFactor not expected")
}

func (f *fakeUserAuthFactorClient) LoginAuthFactor(context.Context, *qrdbtransport.AuthFactorLoginRequest) (*qrdbtransport.AuthFactorLoginResponse, error) {
	return nil, errors.New("LoginAuthFactor not expected")
}

// stubCredentialStore mirrors the PRODUCTION qrdb-backed credential store the
// write-through actually wraps: Save is an UPSERT (a KV Put), so
// re-registering the same authenticator refreshes the record instead of
// erroring. xkms's MemoryCredentialStore rejects duplicates, which is the
// wrong semantics for the compensation tests. Save and Delete failures are
// injectable so the transactional paths can be driven deterministically.
type stubCredentialStore struct {
	creds     map[string]*xkmswebauthn.Credential
	saveErr   error
	deleteErr error
	deletes   [][]byte
}

func newStubCredentialStore() *stubCredentialStore {
	return &stubCredentialStore{creds: make(map[string]*xkmswebauthn.Credential)}
}

func (s *stubCredentialStore) key(credID []byte) string {
	return base64.RawURLEncoding.EncodeToString(credID)
}

func (s *stubCredentialStore) Save(_ context.Context, cred *xkmswebauthn.Credential) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.creds[s.key(cred.ID)] = cred
	return nil
}

func (s *stubCredentialStore) GetByCredentialID(_ context.Context, credID []byte) (*xkmswebauthn.Credential, error) {
	cred, ok := s.creds[s.key(credID)]
	if !ok {
		return nil, xkmswebauthn.ErrCredentialNotFound
	}
	return cred, nil
}

func (s *stubCredentialStore) Delete(_ context.Context, credID []byte) error {
	s.deletes = append(s.deletes, credID)
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.creds, s.key(credID))
	return nil
}

func (s *stubCredentialStore) GetByUserID(context.Context, []byte) ([]*xkmswebauthn.Credential, error) {
	return nil, errors.New("GetByUserID not expected")
}

func (s *stubCredentialStore) Update(context.Context, *xkmswebauthn.Credential) error {
	return errors.New("Update not expected")
}

func (s *stubCredentialStore) UpdateSignCount(context.Context, *xkmswebauthn.Credential, uint32) error {
	return errors.New("UpdateSignCount not expected")
}

func (s *stubCredentialStore) DeleteByUserID(context.Context, []byte) error {
	return errors.New("DeleteByUserID not expected")
}

// =============================================================================
// Fixtures
// =============================================================================

const testWriteThroughTenant = "acme"

// testUserHandle is the qrdb uint64 user id in its canonical 8-byte big-endian
// WebAuthn handle form — the exact encoding xkms's qrdb adapter uses.
func testUserHandle(id uint64) []byte {
	h := make([]byte, 8)
	binary.BigEndian.PutUint64(h, id)
	return h
}

// testCredential builds a WebAuthn credential owned by the given qrdb user id.
func testCredential(userID uint64, credID []byte) *xkmswebauthn.Credential {
	cred := &xkmswebauthn.Credential{
		ID:              credID,
		UserID:          testUserHandle(userID),
		PublicKey:       []byte("cose-public-key"),
		AttestationType: "none",
	}
	cred.Authenticator.AAGUID = []byte{0xaa, 0xbb, 0xcc, 0xdd}
	return cred
}

// newTestWriteThrough builds the decorator over xkms's real in-memory stores so
// the tests exercise genuine persistence semantics rather than a mock.
func newTestWriteThrough(t *testing.T, factors qrdbtransport.UserAuthFactorClient) (*webAuthnFactorWriteThrough, xkmswebauthn.UserStore, xkmswebauthn.CredentialStore) {
	t.Helper()
	waStores := webauthnstores.NewStores(t)
	users, creds := waStores.Users, waStores.Credentials
	wt, err := newWebAuthnFactorWriteThrough(creds, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}
	return wt, users, creds
}

// errTestCredentialNotFound is go-xkms's credential-store not-found sentinel,
// for test files that reach the WebAuthn types through the SDK aliases.
var errTestCredentialNotFound = xkmswebauthn.ErrCredentialNotFound

// errTestCredentialOwnerMismatch is go-xkms's refusal of a credential write
// that names another owner, for the same test files.
var errTestCredentialOwnerMismatch = xkmswebauthn.ErrCredentialOwnerMismatch

type tenantRoutedWebAuthnFactorClient struct {
	qrdbtransport.UserAuthFactorClient
	svc qrdbsdk.UserAuthFactorServicer
}

func (c *tenantRoutedWebAuthnFactorClient) AddAuthFactor(ctx context.Context, req *qrdbtransport.AuthFactorAddRequest) (*qrdbtransport.AuthFactorAddResponse, error) {
	factor := &qrdbsdk.AuthFactor{
		UserID:         req.UserID,
		Type:           qrdbsdk.AuthFactorType(req.Type),
		Label:          req.Label,
		Credential:     append([]byte(nil), req.Credential...),
		SPKICredential: append([]byte(nil), req.SPKICredential...),
		Metadata:       req.Metadata,
		CreatedBy:      req.CreatedBy,
	}
	if err := c.svc.Add(ctx, req.UserID, factor); err != nil {
		return nil, err
	}
	return &qrdbtransport.AuthFactorAddResponse{Factor: authFactorRecordFromSDK(factor)}, nil
}

func (c *tenantRoutedWebAuthnFactorClient) LoginAuthFactor(ctx context.Context, req *qrdbtransport.AuthFactorLoginRequest) (*qrdbtransport.AuthFactorLoginResponse, error) {
	factor, err := c.svc.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorType(req.Type), req.LookupKey)
	if err != nil {
		return nil, err
	}
	return &qrdbtransport.AuthFactorLoginResponse{
		UserID:   factor.UserID,
		TenantID: contextTenant(ctx),
		Active:   true,
		Factor:   authFactorRecordFromSDK(factor),
	}, nil
}

func (c *tenantRoutedWebAuthnFactorClient) AddAttested(ctx context.Context, userID uint64, factor *qrdbsdk.AuthFactor, attestation qrdbsdk.VerifiedAttestation) error {
	recorder, ok := c.svc.(qrdbsdk.AttestationRecorder)
	if !ok {
		return c.svc.Add(ctx, userID, factor)
	}
	return recorder.AddAttested(ctx, userID, factor, attestation)
}

func (c *tenantRoutedWebAuthnFactorClient) RotateAttested(ctx context.Context, oldID string, factor *qrdbsdk.AuthFactor, attestation qrdbsdk.VerifiedAttestation) error {
	recorder, ok := c.svc.(qrdbsdk.AttestationRecorder)
	if !ok {
		return c.svc.Rotate(ctx, oldID, factor)
	}
	return recorder.RotateAttested(ctx, oldID, factor, attestation)
}

func (c *tenantRoutedWebAuthnFactorClient) ListAuthFactors(ctx context.Context, req *qrdbtransport.AuthFactorListRequest) (*qrdbtransport.AuthFactorListResponse, error) {
	factors, err := c.svc.List(ctx, req.UserID)
	if err != nil {
		return nil, err
	}
	resp := &qrdbtransport.AuthFactorListResponse{}
	for _, factor := range factors {
		resp.Factors = append(resp.Factors, authFactorRecordFromSDK(factor))
	}
	return resp, nil
}

func (c *tenantRoutedWebAuthnFactorClient) RemoveAuthFactor(ctx context.Context, req *qrdbtransport.AuthFactorRemoveRequest) (*qrdbtransport.AuthFactorRemoveResponse, error) {
	if err := c.svc.Remove(ctx, req.FactorID, req.Force); err != nil {
		return nil, err
	}
	return &qrdbtransport.AuthFactorRemoveResponse{}, nil
}

func authFactorRecordFromSDK(factor *qrdbsdk.AuthFactor) qrdbtransport.AuthFactorRecord {
	return qrdbtransport.AuthFactorRecord{
		ID:             factor.ID,
		UserID:         factor.UserID,
		Type:           string(factor.Type),
		Label:          factor.Label,
		Credential:     append([]byte(nil), factor.Credential...),
		SPKICredential: append([]byte(nil), factor.SPKICredential...),
		Metadata:       factor.Metadata,
		RegisteredAt:   factor.RegisteredAt,
		LastUsedAt:     factor.LastUsedAt,
		RevokedAt:      factor.RevokedAt,
		CreatedBy:      factor.CreatedBy,
	}
}

// seedUser stores a user under the given qrdb user id so the label lookup
// resolves. MemoryUserStore.Save keys by the user's WebAuthn handle, so the
// handle must be the big-endian qrdb id the credential carries.
func seedUser(t *testing.T, users xkmswebauthn.UserStore, id uint64, email, displayName string) {
	t.Helper()
	webauthnstores.SeedAccount(t, users, id, email, displayName)
	user := xkmswebauthn.NewDefaultUser(testUserHandle(id), email, displayName)
	if err := users.Save(context.Background(), user); err != nil {
		t.Fatalf("seed user: %v", err)
	}
}

// =============================================================================
// Success path
// =============================================================================

// TestWriteThroughSave_EnrollsLoginResolvableFactor is the headline regression
// guard: a completed registration must write a qrdb fido2 factor whose
// Credential is byte-identical to the base64url credential id the login proof
// reduces to. Without it a browser-registered passkey can never complete a
// CLI/SDK login.
func TestWriteThroughSave_EnrollsLoginResolvableFactor(t *testing.T) {
	t.Parallel()
	factors := &fakeUserAuthFactorClient{}
	wt, users, creds := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	credID := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	if err := wt.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if len(factors.added) != 1 {
		t.Fatalf("expected exactly one factor enrollment, got %d", len(factors.added))
	}
	req := factors.added[0]

	if req.UserID != 42 {
		t.Errorf("factor must bind to the qrdb uint64 user id decoded from the WebAuthn handle: got %d", req.UserID)
	}
	if req.Type != string(qrdbtransport.FactorTypeFIDO2) {
		t.Errorf("factor type = %q, want %q", req.Type, qrdbtransport.FactorTypeFIDO2)
	}
	// Raw credential-ID bytes, no text encoding (maintainer decision 2026-12-11).
	if !bytes.Equal(req.Credential, credID) {
		t.Errorf("factor credential = %x, want the raw credential id %x", req.Credential, credID)
	}
	if req.Label != "alice's yubikey" {
		t.Errorf("factor label = %q, want the WebAuthn display name", req.Label)
	}
	if req.Metadata["tenant_id"] != testWriteThroughTenant {
		t.Errorf("factor metadata tenant_id = %q, want %q", req.Metadata["tenant_id"], testWriteThroughTenant)
	}
	// The ceremony records the model under the RESERVED key, so a direct-write
	// caller cannot produce a field indistinguishable from a proven one.
	if req.Metadata[AuthFactorMetadataAttestAAGUID] != "aabbccdd" {
		t.Errorf("factor metadata %s = %q, want the hex AAGUID",
			AuthFactorMetadataAttestAAGUID, req.Metadata[AuthFactorMetadataAttestAAGUID])
	}
	if req.Metadata["attestation_type"] != "none" {
		t.Errorf("factor metadata attestation_type = %q, want %q", req.Metadata["attestation_type"], "none")
	}
	if req.CreatedBy != webAuthnFactorCreatedBy {
		t.Errorf("factor created_by = %q, want %q", req.CreatedBy, webAuthnFactorCreatedBy)
	}

	// The credential itself must still be persisted in the xkms store.
	if _, err := creds.GetByCredentialID(context.Background(), credID); err != nil {
		t.Errorf("credential must remain persisted after a successful enrollment: %v", err)
	}
}

// absentAsNilKV reports a missing key as (nil, nil), the kvstore.KVStore
// convention: the pinned go-qrdb factor service decides its guarded writes on
// that or its own typed not-found, and fails the decision on any other error.
type absentAsNilKV struct {
	*routingTestKV
}

func (k *absentAsNilKV) Get(ctx context.Context, key string) ([]byte, error) {
	v, err := k.routingTestKV.Get(ctx, key)
	var qe *dberrors.QBError
	if errors.As(err, &qe) && qe.Code == dberrors.ErrNotFound {
		return nil, nil
	}
	return v, err
}

func TestWriteThroughSave_TenantRoutedFactorResolvesForSameTenantOnly(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	kv.barrierTenant(testWriteThroughTenant)
	kv.barrierTenant("tenant-b")

	svc, err := qrdbsdk.NewUserAuthFactorService(qrdbsdk.UserAuthFactorServiceConfig{KV: &absentAsNilKV{routingTestKV: kv}})
	if err != nil {
		t.Fatalf("NewUserAuthFactorService: %v", err)
	}
	factors := &tenantRoutedWebAuthnFactorClient{svc: svc}
	wt, users, _ := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's tenant-a key")

	ctxA := qrdbsdk.ContextWithTenant(context.Background(), testWriteThroughTenant)
	ctxB := qrdbsdk.ContextWithTenant(context.Background(), "tenant-b")
	credID := []byte("tenant-a-webauthn-credential")
	if err := wt.Save(ctxA, testCredential(42, credID)); err != nil {
		t.Fatalf("Save tenant A credential: %v", err)
	}

	lookupKey := append([]byte(nil), credID...)
	login, err := factors.LoginAuthFactor(ctxA, &qrdbtransport.AuthFactorLoginRequest{
		Type:      string(qrdbtransport.FactorTypeFIDO2),
		LookupKey: lookupKey,
	})
	if err != nil {
		t.Fatalf("tenant A login lookup: %v", err)
	}
	if login.UserID != 42 {
		t.Fatalf("tenant A login user id = %d, want 42", login.UserID)
	}
	if string(login.Factor.Credential) != string(lookupKey) {
		t.Fatalf("tenant A factor credential = %q, want %q", login.Factor.Credential, lookupKey)
	}

	if _, err := factors.LoginAuthFactor(ctxB, &qrdbtransport.AuthFactorLoginRequest{
		Type:      string(qrdbtransport.FactorTypeFIDO2),
		LookupKey: lookupKey,
	}); err == nil {
		t.Fatal("tenant B login lookup resolved tenant A WebAuthn factor")
	}
}

// TestWriteThroughDelete_RevokesFactorInTheStoresTenant is the tenant
// deletion path: a system administrator deletes another tenant, so the
// credential sweep runs with the administrator's tenant on the context. The
// write-through belongs to one relying party's tenant, and the factor it
// revokes lives in that tenant's keyspace, so the revocation must resolve
// there and not in the caller's tenant. Before the fix the revocation
// resolved in the caller's tenant and left the factor active.
func TestWriteThroughDelete_RevokesFactorInTheStoresTenant(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant(testWriteThroughTenant)
	kv.barrierTenant("system")

	svc, err := qrdbsdk.NewUserAuthFactorService(qrdbsdk.UserAuthFactorServiceConfig{KV: &absentAsNilKV{routingTestKV: kv}})
	if err != nil {
		t.Fatalf("NewUserAuthFactorService: %v", err)
	}
	factors := &tenantRoutedWebAuthnFactorClient{svc: svc}
	wt, users, creds := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's acme key")

	tenantCtx := qrdbsdk.ContextWithTenant(context.Background(), testWriteThroughTenant)
	adminCtx := qrdbsdk.ContextWithTenant(context.Background(), "system")
	credID := []byte("acme-webauthn-credential")
	if err := wt.Save(tenantCtx, testCredential(42, credID)); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if err := wt.Delete(adminCtx, credID); err != nil {
		t.Fatalf("Delete from the administrator's tenant: %v", err)
	}
	if _, err := creds.GetByCredentialID(context.Background(), credID); !errors.Is(err, xkmswebauthn.ErrCredentialNotFound) {
		t.Errorf("credential lookup after Delete err = %v, want not found", err)
	}
	listed, err := svc.List(tenantCtx, 42)
	if err != nil {
		t.Fatalf("List in the store's tenant: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("factors in the store's tenant = %d, want 1", len(listed))
	}
	if listed[0].RevokedAt == nil {
		t.Error("the fido2 factor in the store's tenant is still active after Delete")
	}
}

// tenantRecordingFactorClient notes the tenant each enrollment reaches the
// recorder with.
type tenantRecordingFactorClient struct {
	*tenantRoutedWebAuthnFactorClient
	tenants []string
}

func (c *tenantRecordingFactorClient) AddAttested(ctx context.Context, userID uint64, factor *qrdbsdk.AuthFactor, attestation qrdbsdk.VerifiedAttestation) error {
	tenantID, _ := qrdbsdk.TenantFromContext(ctx)
	c.tenants = append(c.tenants, tenantID)
	return c.tenantRoutedWebAuthnFactorClient.AddAttested(ctx, userID, factor, attestation)
}

// TestWriteThroughSave_EnrollsFactorInTheStoresTenant is the self
// registration path: the ceremony is answered before anyone is logged in, so
// its context may carry no tenant, or another one. The factor belongs to the
// store's tenant either way. The second save follows the loss of the stored
// credential: the same authenticator runs the ceremony again and has to find
// the factor the first one enrolled.
func TestWriteThroughSave_EnrollsFactorInTheStoresTenant(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{name: "no tenant", ctx: context.Background()},
		{name: "another tenant", ctx: qrdbsdk.ContextWithTenant(context.Background(), "system")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kv := newRoutingTestKV()
			kv.barrierTenant(testWriteThroughTenant)
			kv.barrierTenant("system")
			svc, err := qrdbsdk.NewUserAuthFactorService(qrdbsdk.UserAuthFactorServiceConfig{KV: &absentAsNilKV{routingTestKV: kv}})
			if err != nil {
				t.Fatalf("NewUserAuthFactorService: %v", err)
			}
			factors := &tenantRecordingFactorClient{tenantRoutedWebAuthnFactorClient: &tenantRoutedWebAuthnFactorClient{svc: svc}}
			wt, users, creds := newTestWriteThrough(t, factors)
			seedUser(t, users, 42, "alice@example.com", "alice's acme key")

			cred := testCredential(42, []byte("acme-webauthn-credential"))
			if err := wt.Save(tc.ctx, cred); err != nil {
				t.Fatalf("first Save: %v", err)
			}
			if err := creds.Delete(tc.ctx, cred.ID); err != nil {
				t.Fatalf("drop the stored credential: %v", err)
			}
			if err := wt.Save(tc.ctx, cred); err != nil {
				t.Errorf("repeated Save: %v", err)
			}

			if len(factors.tenants) != 2 {
				t.Fatalf("enrollments that reached the recorder = %d, want 2", len(factors.tenants))
			}
			for i, got := range factors.tenants {
				if got != testWriteThroughTenant {
					t.Errorf("enrollment %d reached the recorder with tenant %q, want %q", i, got, testWriteThroughTenant)
				}
			}
			listed, err := svc.List(qrdbsdk.ContextWithTenant(context.Background(), testWriteThroughTenant), 42)
			if err != nil {
				t.Fatalf("List in the store's tenant: %v", err)
			}
			if len(listed) != 1 {
				t.Errorf("factors in the store's tenant = %d, want 1", len(listed))
			}
		})
	}
}

// TestWriteThroughSave_LabelFallsBackToEmail proves a registrant with no
// display name still yields a labelled factor, so `auth factor list` is never
// blank.
func TestWriteThroughSave_LabelFallsBackToEmail(t *testing.T) {
	t.Parallel()
	factors := &fakeUserAuthFactorClient{}
	wt, users, _ := newTestWriteThrough(t, factors)
	seedUser(t, users, 7, "bob@example.com", "")

	if err := wt.Save(context.Background(), testCredential(7, []byte{9, 9, 9})); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if got := factors.added[0].Label; got != "bob@example.com" {
		t.Errorf("label = %q, want the registrant email fallback", got)
	}
}

// TestWriteThroughSave_UnknownUserStillEnrolls proves the label lookup is
// best-effort: a user the WebAuthn store cannot resolve must NOT block the
// enrollment, because the factor binding comes from the credential's handle,
// not from the profile read.
//
// The credential presented is manufacturer-attested, because an unresolvable
// profile now means an UNIDENTIFIABLE registrant, and the assurance gate holds
// those to hardware (see TestWriteThroughSave_UnresolvableRegistrantIsHeldToHardware).
// That is a separate control from the one under test here: this test asserts
// that a failed profile read costs the factor its LABEL and nothing else.
func TestWriteThroughSave_UnknownUserStillEnrolls(t *testing.T) {
	t.Parallel()
	factors := &fakeUserAuthFactorClient{}
	gate := NewWebAuthnAttestationGate(WebAuthnAssuranceHardware, hardwareAllowlist(), nil)
	wt, _, _ := newGatedWriteThrough(t, gate, factors)

	cred := attestedCredential(99, []byte{4, 4}, "basic_full", yubiKey5AAGUID)
	if err := wt.Save(verifiedChainContext(yubiKey5AAGUID), cred); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if len(factors.added) != 1 {
		t.Fatalf("expected the factor to be enrolled without a resolvable profile")
	}
	if factors.added[0].Label != "" {
		t.Errorf("label = %q, want empty when the profile cannot be resolved", factors.added[0].Label)
	}
}

// =============================================================================
// Idempotency
// =============================================================================

// TestWriteThroughSave_IdempotentReRegistration proves re-registering the same
// authenticator does not error the ceremony. qrdb answers the duplicate with
// FactorAlreadyEnrolledError; the write-through treats that as success once it
// has confirmed the login-resolvable factor is the registrant's own.
func TestWriteThroughSave_IdempotentReRegistration(t *testing.T) {
	t.Parallel()
	credID := []byte{1, 2, 3}
	factors := &reapableFactorClient{
		fakeUserAuthFactorClient: fakeUserAuthFactorClient{
			addErr: &qrdbtransport.FactorAlreadyEnrolledError{
				Type:     qrdbtransport.FactorTypeFIDO2,
				FactorID: "factor-1",
			},
		},
		// The duplicate is the registrant's own factor: only that makes the
		// re-registration idempotent (#2887).
		stored: []qrdbtransport.AuthFactorRecord{fido2Record("factor-1", 42, credID)},
	}
	wt, users, creds := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	if err := wt.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("a duplicate enrollment must not fail the ceremony: %v", err)
	}
	// The credential must NOT be compensated away — the factor is present.
	if _, err := creds.GetByCredentialID(context.Background(), credID); err != nil {
		t.Errorf("credential must survive an idempotent re-registration: %v", err)
	}
}

func TestWebAuthnWriteThrough_EnrolsRawCredentialID(t *testing.T) {
	factors := &fakeUserAuthFactorClient{}
	wt, users, _ := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	credID := []byte{0xfb, 0xff, 0x00, 0x10, 0x7e}
	if err := wt.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if len(factors.added) != 1 {
		t.Fatalf("expected exactly one factor enrollment, got %d", len(factors.added))
	}
	got := factors.added[0].Credential
	// The pinned go-qrdb indexes the factor by its stored Credential and the
	// pinned verifier compares the raw credential id byte for byte
	// (maintainer decision 2026-12-11), so the stored form is the raw id.
	if !bytes.Equal(got, credID) {
		t.Fatalf("stored fido2 factor credential = %q, want the raw credential id %q", got, credID)
	}
}

func TestWebAuthnWriteThrough_RefusesCredentialOwnedByAnotherAccount(t *testing.T) {
	credID := []byte{9, 8, 7, 6}
	factors := &fakeUserAuthFactorClient{
		addErr: &qrdbtransport.FactorAlreadyEnrolledError{
			Type:     qrdbtransport.FactorTypeFIDO2,
			FactorID: "factor-of-bob",
		},
		// The registrant's own listing does not hold the credential: another
		// account enrolled it.
		listResp: &qrdbtransport.AuthFactorListResponse{Factors: []qrdbtransport.AuthFactorRecord{{
			ID:         "alice-other-key",
			Type:       string(qrdbtransport.FactorTypeFIDO2),
			Credential: []byte{1, 1, 1},
		}}, Total: 1},
	}
	wt, users, creds := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	saveErr := wt.Save(context.Background(), testCredential(42, credID))
	var typed *WebAuthnCredentialOwnedElsewhereError
	if !errors.As(saveErr, &typed) {
		t.Fatalf("error = %T (%v), want *WebAuthnCredentialOwnedElsewhereError", saveErr, saveErr)
	}
	if !typed.Compensated {
		t.Error("the credential this call wrote must be reported as rolled back")
	}
	if typed.CredentialID != base64.RawURLEncoding.EncodeToString(credID) {
		t.Errorf("CredentialID = %q, want the base64url credential id", typed.CredentialID)
	}
	const want = "iam.webauthn.factor: the credential is already registered; the credential was rolled back"
	if saveErr.Error() != want {
		t.Errorf("message = %q, want %q (it must name no account)", saveErr.Error(), want)
	}
	if _, gerr := creds.GetByCredentialID(context.Background(), credID); gerr == nil {
		t.Error("the credential this call wrote must be deleted")
	}
}

func TestWebAuthnWriteThrough_ReRegisterSameAccountStaysIdempotent(t *testing.T) {
	credID := []byte{4, 5, 6, 7}
	factors := &fakeUserAuthFactorClient{
		addErr: &qrdbtransport.FactorAlreadyEnrolledError{
			Type:     qrdbtransport.FactorTypeFIDO2,
			FactorID: "factor-1",
		},
		listResp: &qrdbtransport.AuthFactorListResponse{Factors: []qrdbtransport.AuthFactorRecord{{
			ID:         "factor-1",
			Type:       string(qrdbtransport.FactorTypeFIDO2),
			Credential: webAuthnFactorCredential(credID),
		}}, Total: 1},
	}
	wt, users, creds := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	if err := wt.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("re-registering on the same account must succeed: %v", err)
	}
	if _, err := creds.GetByCredentialID(context.Background(), credID); err != nil {
		t.Errorf("credential must survive a same-account re-registration: %v", err)
	}
}

// TestWebAuthnWriteThrough_RevokedOwnFactorDoesNotCompleteRegistration: the
// factor store keeps a revoked factor's credential index, so enrolling the
// credential again answers "already enrolled". The registrant's revoked
// factor does not count as holding it: the registration is refused and the
// credential this call wrote is rolled back.
func TestWebAuthnWriteThrough_RevokedOwnFactorDoesNotCompleteRegistration(t *testing.T) {
	credID := []byte{4, 5, 6, 7}
	revokedAt := time.Now().UTC()
	factors := &fakeUserAuthFactorClient{
		addErr: &qrdbtransport.FactorAlreadyEnrolledError{
			Type:     qrdbtransport.FactorTypeFIDO2,
			FactorID: "factor-1",
		},
		listResp: &qrdbtransport.AuthFactorListResponse{Factors: []qrdbtransport.AuthFactorRecord{{
			ID:         "factor-1",
			Type:       string(qrdbtransport.FactorTypeFIDO2),
			Credential: []byte(webAuthnCredentialLookupKey(credID)),
			RevokedAt:  &revokedAt,
		}}, Total: 1},
	}
	wt, users, creds := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	saveErr := wt.Save(context.Background(), testCredential(42, credID))
	var typed *WebAuthnCredentialOwnedElsewhereError
	if !errors.As(saveErr, &typed) || !typed.Compensated {
		t.Fatalf("error = %T (%v), want a compensated *WebAuthnCredentialOwnedElsewhereError", saveErr, saveErr)
	}
	if _, err := creds.GetByCredentialID(context.Background(), credID); err == nil {
		t.Error("a registration whose factor is revoked must not keep the credential")
	}
}

func TestWebAuthnWriteThrough_OwnershipListErrorFailsClosed(t *testing.T) {
	credID := []byte{3, 1, 4, 1}
	listErr := errors.New("qrdb list unavailable")
	factors := &fakeUserAuthFactorClient{
		addErr: &qrdbtransport.FactorAlreadyEnrolledError{
			Type:     qrdbtransport.FactorTypeFIDO2,
			FactorID: "factor-1",
		},
		listErr: listErr,
	}
	wt, users, creds := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	saveErr := wt.Save(context.Background(), testCredential(42, credID))
	if saveErr == nil {
		t.Fatal("an ownership check that cannot complete must fail the registration closed")
	}
	if !errors.Is(saveErr, listErr) {
		t.Errorf("error %v must unwrap to the list error", saveErr)
	}
	var typed *WebAuthnCredentialOwnedElsewhereError
	if !errors.As(saveErr, &typed) || !typed.Compensated {
		t.Errorf("error = %T (%v), want a compensated *WebAuthnCredentialOwnedElsewhereError", saveErr, saveErr)
	}
	if _, gerr := creds.GetByCredentialID(context.Background(), credID); gerr == nil {
		t.Error("the credential this call wrote must be rolled back")
	}
}

func TestWebAuthnWriteThrough_RevokeMatchesRawCredentialID(t *testing.T) {
	credID := []byte{0xde, 0xad, 0xbe, 0xef}
	factors := &fakeUserAuthFactorClient{
		listResp: &qrdbtransport.AuthFactorListResponse{Factors: []qrdbtransport.AuthFactorRecord{
			{
				ID:         "factor-raw",
				Type:       string(qrdbtransport.FactorTypeFIDO2),
				Credential: append([]byte(nil), credID...),
			},
			{
				ID:         "factor-b64",
				Type:       string(qrdbtransport.FactorTypeFIDO2),
				Credential: []byte(base64.RawURLEncoding.EncodeToString(credID)),
			},
		}, Total: 2},
	}
	wt, _, creds := newTestWriteThrough(t, factors)
	if err := creds.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("seed credential: %v", err)
	}

	if err := wt.Delete(context.Background(), credID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(factors.removed) != 1 || factors.removed[0] != "factor-raw" {
		t.Fatalf("revoked factors = %v, want only factor-raw", factors.removed)
	}
}

// TestIsFactorAlreadyEnrolled covers both duplicate shapes plus the negative
// cases, so idempotency never silently depends on which qrdb transport the
// server was built with.
func TestIsFactorAlreadyEnrolled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"transport shape", &qrdbtransport.FactorAlreadyEnrolledError{FactorID: "f1"}, true},
		{"wrapped transport shape", &WebAuthnFactorEnrollError{
			Cause: &qrdbtransport.FactorAlreadyEnrolledError{FactorID: "f1"},
		}, true},
		{"unrelated", errors.New("kv unavailable"), false},
		{"not-found", &qrdbtransport.FactorNotFoundError{FactorID: "f1"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := isFactorAlreadyEnrolled(tt.err); got != tt.want {
				t.Errorf("isFactorAlreadyEnrolled(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// =============================================================================
// Failure / compensation
// =============================================================================

// TestWriteThroughSave_CompensatesOnEnrollFailure is the transactional guard:
// when the factor enrollment fails, the credential written moments earlier must
// be rolled back and the ceremony must fail closed. Otherwise the registration
// leaves exactly the orphaned credential this fix exists to prevent.
func TestWriteThroughSave_CompensatesOnEnrollFailure(t *testing.T) {
	t.Parallel()
	enrollErr := errors.New("qrdb unavailable")
	factors := &fakeUserAuthFactorClient{addErr: enrollErr}

	users := webauthnstores.NewStores(t).Users
	inner := newStubCredentialStore()
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	credID := []byte{1, 2, 3}
	saveErr := wt.Save(context.Background(), testCredential(42, credID))
	if saveErr == nil {
		t.Fatal("a failed factor enrollment must fail the registration ceremony closed")
	}

	var typed *WebAuthnFactorEnrollError
	if !errors.As(saveErr, &typed) {
		t.Fatalf("error = %T, want *WebAuthnFactorEnrollError", saveErr)
	}
	if !typed.Compensated {
		t.Error("the credential written by this ceremony must be reported as rolled back")
	}
	if typed.CredentialID != base64.RawURLEncoding.EncodeToString(credID) {
		t.Errorf("CredentialID = %q, want the base64url credential id", typed.CredentialID)
	}
	if !errors.Is(saveErr, enrollErr) {
		t.Error("the enrollment cause must be unwrappable")
	}

	// The orphan must be gone.
	if _, gerr := inner.GetByCredentialID(context.Background(), credID); gerr == nil {
		t.Error("the credential must be deleted when its factor could not be enrolled")
	}
}

// TestWriteThroughSave_DoesNotCompensateAPreExistingCredential proves a retry
// can never destroy a good credential: when the credential already existed
// before this Save, a subsequent enrollment failure leaves it in place.
func TestWriteThroughSave_DoesNotCompensateAPreExistingCredential(t *testing.T) {
	t.Parallel()
	factors := &fakeUserAuthFactorClient{}
	users := webauthnstores.NewStores(t).Users
	inner := newStubCredentialStore()
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	credID := []byte{1, 2, 3}
	cred := testCredential(42, credID)
	if serr := wt.Save(context.Background(), cred); serr != nil {
		t.Fatalf("first Save: %v", serr)
	}

	// Second ceremony over the SAME credential, now with a failing enroll.
	factors.addErr = errors.New("qrdb unavailable")
	saveErr := wt.Save(context.Background(), cred)
	if saveErr == nil {
		t.Fatal("the failed enrollment must still fail closed")
	}
	var typed *WebAuthnFactorEnrollError
	if !errors.As(saveErr, &typed) {
		t.Fatalf("error = %T, want *WebAuthnFactorEnrollError", saveErr)
	}
	if typed.Compensated {
		t.Error("a credential that pre-existed this ceremony must not be rolled back")
	}
	if len(inner.deletes) != 0 {
		t.Errorf("no delete may be issued for a pre-existing credential, got %d", len(inner.deletes))
	}
	if _, gerr := inner.GetByCredentialID(context.Background(), credID); gerr != nil {
		t.Errorf("the pre-existing credential must survive: %v", gerr)
	}
}

// A credential ID already stored for one account must not be overwritten by a
// registration on another account: the refusal comes before anything is
// written, so the original passkey keeps its owner and its public key.
func TestWebAuthnWriteThrough_CrossAccountRegistrationKeepsOriginal(t *testing.T) {
	factors := &fakeUserAuthFactorClient{
		addErr: &qrdbtransport.FactorAlreadyEnrolledError{
			Type:     qrdbtransport.FactorTypeFIDO2,
			FactorID: "factor-of-alice",
		},
		listResp: &qrdbtransport.AuthFactorListResponse{},
	}
	users := webauthnstores.NewStores(t).Users
	inner := newStubCredentialStore()
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")
	seedUser(t, users, 43, "bob@example.com", "bob's yubikey")

	credID := []byte{4, 4, 4, 4}
	original := testCredential(42, credID)
	original.PublicKey = []byte("alice-public-key")
	inner.creds[inner.key(credID)] = original

	foreign := testCredential(43, credID)
	foreign.PublicKey = []byte("bob-public-key")
	saveErr := wt.Save(context.Background(), foreign)
	var typed *WebAuthnCredentialOwnedElsewhereError
	if !errors.As(saveErr, &typed) {
		t.Fatalf("error = %T (%v), want *WebAuthnCredentialOwnedElsewhereError", saveErr, saveErr)
	}
	stored, gerr := inner.GetByCredentialID(context.Background(), credID)
	if gerr != nil {
		t.Fatalf("the original credential must survive: %v", gerr)
	}
	if stored != original {
		t.Error("the stored credential was replaced by the refused registration")
	}
	if !bytes.Equal(stored.UserID, testUserHandle(42)) {
		t.Errorf("stored UserID = %x, want the original owner's handle", stored.UserID)
	}
	if !bytes.Equal(stored.PublicKey, []byte("alice-public-key")) {
		t.Errorf("stored PublicKey = %q, want the original owner's key", stored.PublicKey)
	}
	if len(inner.deletes) != 0 {
		t.Errorf("no delete may be issued for the original credential, got %d", len(inner.deletes))
	}
	if len(factors.addedRequests()) != 0 {
		t.Errorf("no factor enrollment may be attempted, got %d", len(factors.addedRequests()))
	}
}

// TestWebAuthnWriteThrough_ConcurrentRegistrationsKeepWinnersCredential races
// registrations of one credential ID from several accounts. Exactly one may
// enrol, and the credential stored afterwards must be the winner's: a loser
// must neither overwrite it nor roll it back.
func TestWebAuthnWriteThrough_ConcurrentRegistrationsKeepWinnersCredential(t *testing.T) {
	factors := &fakeUserAuthFactorClient{
		firstAddOnly: true,
		listResp:     &qrdbtransport.AuthFactorListResponse{},
	}
	wt, users, creds := newTestWriteThrough(t, factors)
	const racers = 8
	for i := uint64(0); i < racers; i++ {
		seedUser(t, users, 100+i, fmt.Sprintf("user%d@example.com", i), fmt.Sprintf("key %d", i))
	}

	credID := []byte{7, 7, 7, 7}
	start := make(chan struct{})
	errs := make([]error, racers)
	var wg sync.WaitGroup
	for i := uint64(0); i < racers; i++ {
		wg.Add(1)
		go func(i uint64) {
			defer wg.Done()
			cred := testCredential(100+i, credID)
			cred.PublicKey = []byte(fmt.Sprintf("public-key-%d", i))
			<-start
			errs[i] = wt.Save(context.Background(), cred)
		}(i)
	}
	close(start)
	wg.Wait()

	winner := -1
	for i, err := range errs {
		if err == nil {
			if winner >= 0 {
				t.Fatalf("registrations %d and %d both succeeded", winner, i)
			}
			winner = i
		}
	}
	if winner < 0 {
		t.Fatalf("no registration succeeded: %v", errs)
	}
	added := factors.addedRequests()
	if len(added) == 0 || added[0].UserID != 100+uint64(winner) {
		t.Fatalf("the enrolled factor is not the winner's (winner %d)", winner)
	}
	stored, err := creds.GetByCredentialID(context.Background(), credID)
	if err != nil {
		t.Fatalf("the winner's credential must survive the race: %v", err)
	}
	if !bytes.Equal(stored.UserID, testUserHandle(100+uint64(winner))) {
		t.Errorf("stored UserID = %x, want the winner's handle", stored.UserID)
	}
	if want := []byte(fmt.Sprintf("public-key-%d", winner)); !bytes.Equal(stored.PublicKey, want) {
		t.Errorf("stored PublicKey = %q, want %q", stored.PublicKey, want)
	}
}

// TestWriteThroughSave_CompensationLeavesAReplacedCredential: when the
// enrollment fails after another registration replaced the credential this
// call wrote, the rollback must leave the replacement in place.
func TestWriteThroughSave_CompensationLeavesAReplacedCredential(t *testing.T) {
	factors := &fakeUserAuthFactorClient{addErr: errors.New("factor store down")}
	users := webauthnstores.NewStores(t).Users
	inner := newStubCredentialStore()
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	credID := []byte{8, 8, 8, 8}
	cred := testCredential(42, credID)
	replacement := testCredential(43, credID)
	replacement.PublicKey = []byte("bob-public-key")
	inner.creds[inner.key(credID)] = replacement

	if got := wt.compensateCredential(context.Background(), cred, "k", nil); got {
		t.Error("compensation reported a rollback of a credential it did not write")
	}
	if len(inner.deletes) != 0 {
		t.Errorf("no delete may be issued for the replacement, got %d", len(inner.deletes))
	}
	if inner.creds[inner.key(credID)] != replacement {
		t.Error("the replacement credential was overwritten")
	}
}

// A same-account re-registration whose enrollment fails leaves the stored
// credential as it was before the ceremony, not the resubmitted one.
func TestWriteThroughSave_FailedReRegistrationRestoresPrior(t *testing.T) {
	factors := &fakeUserAuthFactorClient{addErr: errors.New("qrdb unavailable")}
	users := webauthnstores.NewStores(t).Users
	inner := newStubCredentialStore()
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")

	credID := []byte{5, 5, 5}
	original := testCredential(42, credID)
	original.PublicKey = []byte("first-key")
	inner.creds[inner.key(credID)] = original

	again := testCredential(42, credID)
	again.PublicKey = []byte("second-key")
	if saveErr := wt.Save(context.Background(), again); saveErr == nil {
		t.Fatal("the failed enrollment must fail closed")
	}
	stored, gerr := inner.GetByCredentialID(context.Background(), credID)
	if gerr != nil {
		t.Fatalf("the prior credential must survive: %v", gerr)
	}
	if !bytes.Equal(stored.PublicKey, []byte("first-key")) {
		t.Errorf("stored PublicKey = %q, want the prior credential restored", stored.PublicKey)
	}
}

// TestWriteThroughSave_ReportsFailedCompensation proves a rollback that itself
// fails is reported honestly (Compensated=false) instead of claiming a clean
// state the store is not in.
func TestWriteThroughSave_ReportsFailedCompensation(t *testing.T) {
	t.Parallel()
	factors := &fakeUserAuthFactorClient{addErr: errors.New("qrdb unavailable")}
	users := webauthnstores.NewStores(t).Users
	// The registrant is seeded because the assurance gate holds an
	// UNIDENTIFIABLE registrant to hardware; this test is about compensation
	// ordering, not about identity, so it uses a resolvable one.
	seedUser(t, users, 42, "alice@example.com", "alice")
	inner := newStubCredentialStore()
	inner.deleteErr = errors.New("kv delete failed")
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}

	saveErr := wt.Save(context.Background(), testCredential(42, []byte{1, 2, 3}))
	var typed *WebAuthnFactorEnrollError
	if !errors.As(saveErr, &typed) {
		t.Fatalf("error = %T, want *WebAuthnFactorEnrollError", saveErr)
	}
	if typed.Compensated {
		t.Error("Compensated must be false when the rollback itself failed")
	}
	if typed.Error() == "" {
		t.Error("the typed error must render a message")
	}
}

// TestWriteThroughSave_InnerSaveFailureSkipsEnrollment proves the enrollment
// never runs when the credential could not be persisted — an enroll-first
// ordering would leave a factor pointing at a credential that does not exist.
func TestWriteThroughSave_InnerSaveFailureSkipsEnrollment(t *testing.T) {
	t.Parallel()
	factors := &fakeUserAuthFactorClient{}
	users := webauthnstores.NewStores(t).Users
	seedUser(t, users, 42, "alice@example.com", "alice")
	storeErr := errors.New("kv put failed")
	inner := newStubCredentialStore()
	inner.saveErr = storeErr
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}

	if serr := wt.Save(context.Background(), testCredential(42, []byte{1, 2, 3})); !errors.Is(serr, storeErr) {
		t.Fatalf("Save error = %v, want the inner store failure", serr)
	}
	if len(factors.added) != 0 {
		t.Error("no factor may be enrolled when the credential was not persisted")
	}
}

// TestWriteThroughSave_RejectsMalformedUserHandle proves a credential whose
// user handle is not the canonical 8-byte qrdb id fails closed BEFORE anything
// is written, rather than enrolling a factor against a bogus user id.
func TestWriteThroughSave_RejectsMalformedUserHandle(t *testing.T) {
	t.Parallel()
	factors := &fakeUserAuthFactorClient{}
	wt, _, creds := newTestWriteThrough(t, factors)

	credID := []byte{1, 2, 3}
	err := wt.Save(context.Background(), &xkmswebauthn.Credential{
		ID:     credID,
		UserID: []byte{1, 2, 3}, // not an 8-byte big-endian handle
	})
	if err == nil {
		t.Fatal("a malformed user handle must fail the ceremony closed")
	}
	var typed *WebAuthnFactorEnrollError
	if !errors.As(err, &typed) {
		t.Fatalf("error = %T, want *WebAuthnFactorEnrollError", err)
	}
	if len(factors.added) != 0 {
		t.Error("no factor may be enrolled for a malformed handle")
	}
	if _, gerr := creds.GetByCredentialID(context.Background(), credID); gerr == nil {
		t.Error("no credential may be persisted for a malformed handle")
	}
}

// TestWriteThroughSave_RejectsNilCredential proves a nil credential is refused
// with a typed error instead of being handed to the inner store, which is not
// required to nil-check before dereferencing.
func TestWriteThroughSave_RejectsNilCredential(t *testing.T) {
	t.Parallel()
	factors := &fakeUserAuthFactorClient{}
	wt, _, _ := newTestWriteThrough(t, factors)

	err := wt.Save(context.Background(), nil)
	var typed *WebAuthnFactorStoreConfigError
	if !errors.As(err, &typed) {
		t.Fatalf("error = %v, want *WebAuthnFactorStoreConfigError", err)
	}
	if typed.Field != "credential" {
		t.Errorf("Field = %q, want %q", typed.Field, "credential")
	}
	if len(factors.added) != 0 {
		t.Error("no factor may be enrolled for a nil credential")
	}
}

// TestWriteThroughSave_EmptyCredentialIDDelegates proves a credential with no
// id is handed straight to the inner store — its validation owns that case —
// and that no factor is enrolled for an unkeyable credential.
func TestWriteThroughSave_EmptyCredentialIDDelegates(t *testing.T) {
	t.Parallel()
	factors := &fakeUserAuthFactorClient{}
	inner := newStubCredentialStore()
	wt, err := newWebAuthnFactorWriteThrough(
		inner, webauthnstores.NewStores(t).Users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}

	if serr := wt.Save(context.Background(), &xkmswebauthn.Credential{UserID: testUserHandle(42)}); serr != nil {
		t.Fatalf("Save must delegate, got %v", serr)
	}
	if len(factors.added) != 0 {
		t.Error("no factor may be enrolled for a credential with no id")
	}
}

// =============================================================================
// Construction
// =============================================================================

// TestNewWebAuthnFactorWriteThrough_RequiresEveryDependency proves the
// decorator fails closed at construction. A nil factor client would silently
// reproduce the split-store bug (registration succeeds, login can never
// resolve), so it must be a startup error, not a runtime no-op.
func TestNewWebAuthnFactorWriteThrough_RequiresEveryDependency(t *testing.T) {
	t.Parallel()
	waStores := webauthnstores.NewStores(t)
	users, creds := waStores.Users, waStores.Credentials
	factors := &fakeUserAuthFactorClient{}

	tests := []struct {
		name      string
		inner     xkmswebauthn.CredentialStore
		users     xkmswebauthn.UserStore
		factors   qrdbtransport.UserAuthFactorClient
		tenantID  string
		wantField string
	}{
		{"nil credential store", nil, users, factors, testWriteThroughTenant, "CredentialStore"},
		{"nil user store", creds, nil, factors, testWriteThroughTenant, "UserStore"},
		{"nil factor client", creds, users, nil, testWriteThroughTenant, "UserAuthFactorClient"},
		{"empty tenant", creds, users, factors, "", "tenantID"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newWebAuthnFactorWriteThrough(tt.inner, tt.users, tt.factors, recorderOf(tt.factors), tt.tenantID, permissiveTestGate(), nil)
			var typed *WebAuthnFactorStoreConfigError
			if !errors.As(err, &typed) {
				t.Fatalf("error = %v, want *WebAuthnFactorStoreConfigError", err)
			}
			if typed.Field != tt.wantField {
				t.Errorf("Field = %q, want %q", typed.Field, tt.wantField)
			}
		})
	}
}

// TestNewWebAuthnFactorWriteThrough_DefaultsLogger proves a nil logger is
// tolerated (production always supplies one; tests should not have to).
func TestNewWebAuthnFactorWriteThrough_DefaultsLogger(t *testing.T) {
	t.Parallel()
	wt, err := newWebAuthnFactorWriteThrough(
		webauthnstores.NewStores(t).Credentials,
		webauthnstores.NewStores(t).Users,
		&fakeUserAuthFactorClient{},
		recorderOf(&fakeUserAuthFactorClient{}),
		testWriteThroughTenant,
		permissiveTestGate(),
		nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}
	if wt.logger == nil {
		t.Error("a nil logger must default to slog.Default()")
	}
}

// TestWebAuthnFactorErrors_RenderAndUnwrap covers the typed errors' zero-value
// and unwrap behaviour so callers can rely on errors.Is / errors.As.
func TestWebAuthnFactorErrors_RenderAndUnwrap(t *testing.T) {
	t.Parallel()
	var nilEnroll *WebAuthnFactorEnrollError
	if nilEnroll.Error() == "" {
		t.Error("a nil WebAuthnFactorEnrollError must still render")
	}
	if nilEnroll.Unwrap() != nil {
		t.Error("a nil WebAuthnFactorEnrollError must unwrap to nil")
	}

	cause := errors.New("boom")
	enroll := &WebAuthnFactorEnrollError{CredentialID: "abc", Cause: cause}
	if !errors.Is(enroll, cause) {
		t.Error("the cause must be unwrappable")
	}

	var nilCfg *WebAuthnFactorStoreConfigError
	if nilCfg.Error() == "" {
		t.Error("a nil WebAuthnFactorStoreConfigError must still render")
	}
	if (&WebAuthnFactorStoreConfigError{}).Error() == "" {
		t.Error("an empty-field config error must still render")
	}
}

// TestWebAuthnCredentialLookupKey pins the encoding contract shared with the
// login path: the factor lookup key is the unpadded base64url credential id.
func TestWebAuthnCredentialLookupKey(t *testing.T) {
	t.Parallel()
	got := webAuthnCredentialLookupKey([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
	if want := "AQIDBAUGBwgJCgsMDQ4PEA"; got != want {
		t.Errorf("lookup key = %q, want %q", got, want)
	}
	if got := webAuthnCredentialLookupKey(nil); got != "" {
		t.Errorf("empty credential id must encode to an empty key, got %q", got)
	}
}
