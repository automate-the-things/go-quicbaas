//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// errBarrierBoom is a generic (non-QBError) failure used to drive the
// 500-class error branch of every barrier handler.
var errBarrierBoom = stderrors.New("barrier boom")

// fakeBarrierService is a hand-written test double for service.BarrierServicer.
// Methods delegate to optional function fields so a test can shape each path.
type fakeBarrierService struct {
	statusFn           func(ctx context.Context) (*qrdbtransport.BarrierStatusResponse, error)
	initializeFn       func(ctx context.Context, secret []byte) error
	unsealFn           func(ctx context.Context, secret []byte) error
	sealFn             func(ctx context.Context, req *service.BarrierSealRequest) error
	initShamirFn       func(ctx context.Context, secret []byte, threshold, total int) (*qrdbtransport.BarrierInitializeShamirResponse, error)
	unsealWithShareFn  func(ctx context.Context, share string) (*qrdbtransport.BarrierUnsealShareResponse, error)
	unsealWithSharesFn func(ctx context.Context, shares []string) error
	rekeyFn            func(ctx context.Context, threshold, total int) (*qrdbtransport.BarrierRekeyResponse, error)
	genRecoveryFn      func(ctx context.Context, threshold, total int) (*qrdbtransport.BarrierRecoveryKeysResponse, error)
	recoverWithKeysFn  func(ctx context.Context, keys []string) error
	deleteRecoveryFn   func(ctx context.Context) error
	hasRecoveryFn      func(ctx context.Context) (bool, error)
	genRootTokenFn     func(ctx context.Context, shares []string) (*qrdbtransport.BarrierRootTokenResponse, error)
	enableEncryptionFn func(ctx context.Context, tenantID string, opts qrdbsdk.MigrationOptions) error

	// Copies of the requests the facade received, so tests can assert the
	// PINs and strategy were forwarded unchanged.
	gotInit       qrdbtransport.BarrierInitializeRequest
	gotInitShamir qrdbtransport.BarrierInitializeShamirRequest
	gotRekey      qrdbtransport.BarrierRekeyRequest
	gotGenRecover qrdbtransport.BarrierGenerateRecoveryKeysRequest
}

func (f *fakeBarrierService) BarrierStatus(ctx context.Context) (*qrdbtransport.BarrierStatusResponse, error) {
	if f.statusFn != nil {
		return f.statusFn(ctx)
	}
	return &qrdbtransport.BarrierStatusResponse{}, nil
}

func (f *fakeBarrierService) BarrierInitialize(ctx context.Context, req *qrdbtransport.BarrierInitializeRequest) error {
	f.gotInit = *req
	if f.initializeFn != nil {
		return f.initializeFn(ctx, req.Secret)
	}
	return nil
}

func (f *fakeBarrierService) BarrierUnseal(ctx context.Context, secret []byte) error {
	if f.unsealFn != nil {
		return f.unsealFn(ctx, secret)
	}
	return nil
}

func (f *fakeBarrierService) BarrierSeal(ctx context.Context, req *service.BarrierSealRequest) error {
	if f.sealFn != nil {
		return f.sealFn(ctx, req)
	}
	return nil
}

func (f *fakeBarrierService) BarrierInitializeShamir(ctx context.Context, req *qrdbtransport.BarrierInitializeShamirRequest) (*qrdbtransport.BarrierInitializeShamirResponse, error) {
	f.gotInitShamir = *req
	if f.initShamirFn != nil {
		return f.initShamirFn(ctx, req.Secret, req.Threshold, req.TotalShares)
	}
	return &qrdbtransport.BarrierInitializeShamirResponse{}, nil
}

func (f *fakeBarrierService) BarrierUnsealWithShare(ctx context.Context, share string) (*qrdbtransport.BarrierUnsealShareResponse, error) {
	if f.unsealWithShareFn != nil {
		return f.unsealWithShareFn(ctx, share)
	}
	return &qrdbtransport.BarrierUnsealShareResponse{}, nil
}

func (f *fakeBarrierService) BarrierUnsealWithShares(ctx context.Context, shares []string) error {
	if f.unsealWithSharesFn != nil {
		return f.unsealWithSharesFn(ctx, shares)
	}
	return nil
}

func (f *fakeBarrierService) BarrierRekey(ctx context.Context, req *qrdbtransport.BarrierRekeyRequest) (*qrdbtransport.BarrierRekeyResponse, error) {
	f.gotRekey = *req
	if f.rekeyFn != nil {
		return f.rekeyFn(ctx, req.Threshold, req.Total)
	}
	return &qrdbtransport.BarrierRekeyResponse{}, nil
}

func (f *fakeBarrierService) BarrierGenerateRecoveryKeys(ctx context.Context, req *qrdbtransport.BarrierGenerateRecoveryKeysRequest) (*qrdbtransport.BarrierRecoveryKeysResponse, error) {
	f.gotGenRecover = *req
	if f.genRecoveryFn != nil {
		return f.genRecoveryFn(ctx, req.Threshold, req.Total)
	}
	return &qrdbtransport.BarrierRecoveryKeysResponse{}, nil
}

func (f *fakeBarrierService) BarrierRecoverWithKeys(ctx context.Context, keys []string) error {
	if f.recoverWithKeysFn != nil {
		return f.recoverWithKeysFn(ctx, keys)
	}
	return nil
}

func (f *fakeBarrierService) BarrierDeleteRecoveryKeys(ctx context.Context) error {
	if f.deleteRecoveryFn != nil {
		return f.deleteRecoveryFn(ctx)
	}
	return nil
}

func (f *fakeBarrierService) BarrierHasRecoveryKeys(ctx context.Context) (bool, error) {
	if f.hasRecoveryFn != nil {
		return f.hasRecoveryFn(ctx)
	}
	return false, nil
}

func (f *fakeBarrierService) BarrierGenerateRootToken(ctx context.Context, shares []string) (*qrdbtransport.BarrierRootTokenResponse, error) {
	if f.genRootTokenFn != nil {
		return f.genRootTokenFn(ctx, shares)
	}
	return &qrdbtransport.BarrierRootTokenResponse{}, nil
}

func (f *fakeBarrierService) EnableEncryption(ctx context.Context, tenantID string, opts qrdbsdk.MigrationOptions) error {
	if f.enableEncryptionFn != nil {
		return f.enableEncryptionFn(ctx, tenantID, opts)
	}
	return nil
}

// barrierServer installs the given barrier service on a router-backed server.
func barrierServer(t *testing.T, svc service.BarrierServicer) *Server {
	t.Helper()
	s, _, cleanup := setupMockServer(t)
	t.Cleanup(cleanup)
	s.SetBarrierService(svc)
	return s
}

func doBarrierReq(t *testing.T, s *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, r)
	return w
}

// =============================================================================
// Status
// =============================================================================

func TestHandleBarrierStatus_OK(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339)
	svc := &fakeBarrierService{
		statusFn: func(ctx context.Context) (*qrdbtransport.BarrierStatusResponse, error) {
			return &qrdbtransport.BarrierStatusResponse{
				Sealed:         true,
				Strategy:       "shamir",
				HardwareBacked: true,
				InitializedAt:  now,
			}, nil
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodGet, "/api/v1/barrier/status", "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["sealed"] != true || resp["strategy"] != "shamir" || resp["hardware_backed"] != true {
		t.Fatalf("unexpected status body: %v", resp)
	}
	if _, ok := resp["initialized_at"]; !ok {
		t.Fatalf("expected initialized_at in body: %v", resp)
	}
}

func TestHandleBarrierStatus_ZeroTimeOmitsInitializedAt(t *testing.T) {
	svc := &fakeBarrierService{
		statusFn: func(ctx context.Context) (*qrdbtransport.BarrierStatusResponse, error) {
			return &qrdbtransport.BarrierStatusResponse{Sealed: false, Strategy: "none"}, nil
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodGet, "/api/v1/barrier/status", "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "initialized_at") {
		t.Fatalf("zero InitializedAt should be omitted: %s", w.Body.String())
	}
}

func TestHandleBarrierStatus_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{
		statusFn: func(ctx context.Context) (*qrdbtransport.BarrierStatusResponse, error) {
			return nil, errBarrierBoom
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodGet, "/api/v1/barrier/status", "")
	if w.Code < 500 {
		t.Fatalf("expected 5xx error, got %d", w.Code)
	}
}

// =============================================================================
// Initialize / Unseal / Seal
// =============================================================================

func TestHandleBarrierInitialize(t *testing.T) {
	var gotSecret string
	svc := &fakeBarrierService{
		// Copy: the handler wipes this slice once the call returns.
		initializeFn: func(ctx context.Context, secret []byte) error { gotSecret = string(secret); return nil },
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/initialize", `{"secret":"czNjcjN0"}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", w.Code)
	}
	if gotSecret != "s3cr3t" {
		t.Fatalf("expected secret to be forwarded, got %q", gotSecret)
	}
}

func TestHandleBarrierInitialize_BadJSON(t *testing.T) {
	w := doBarrierReq(t, barrierServer(t, &fakeBarrierService{}), http.MethodPost, "/api/v1/barrier/initialize", `{bad`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleBarrierInitialize_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{
		initializeFn: func(ctx context.Context, secret []byte) error { return errBarrierBoom },
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/initialize", `{"secret":"eA=="}`)
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

func TestHandleBarrierUnseal(t *testing.T) {
	svc := &fakeBarrierService{unsealFn: func(ctx context.Context, secret []byte) error { return nil }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/unseal", `{"secret":"eA=="}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", w.Code)
	}
}

func TestHandleBarrierUnseal_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{unsealFn: func(ctx context.Context, secret []byte) error { return errBarrierBoom }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/unseal", `{"secret":"eA=="}`)
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

func TestHandleBarrierSeal(t *testing.T) {
	svc := &fakeBarrierService{sealFn: func(_ context.Context, req *service.BarrierSealRequest) error {
		if len(req.SOPIN) != 0 {
			t.Errorf("an empty body must reach the service with no SO PIN, got %q", req.SOPIN)
		}
		return nil
	}}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/seal", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", w.Code)
	}
}

// soPINCheckingSeal stands in for a service whose PIN backend holds want: it
// refuses any other PIN with the service's typed forbidden error and keeps
// the PIN slice it received so the caller can check it was wiped.
func soPINCheckingSeal(want string, got *[]byte) func(context.Context, *service.BarrierSealRequest) error {
	return func(_ context.Context, req *service.BarrierSealRequest) error {
		*got = req.SOPIN
		if string(req.SOPIN) != want {
			return &dberrors.QBError{Code: dberrors.ErrForbidden, Op: "barrier.Seal", Err: qrdbsdk.ErrPINInvalid}
		}
		return nil
	}
}

func TestHandleBarrierSeal_SOPIN(t *testing.T) {
	const soPIN = "so-pin-1234"
	tests := []struct {
		name     string
		path     string
		body     string
		wantCode int
	}{
		{name: "right PIN seals", path: "/api/v1/barrier/seal", body: `{"so_pin":"` + soPIN + `"}`, wantCode: http.StatusNoContent},
		{name: "right PIN seals on the qrdb route", path: "/v1/barrier/seal", body: `{"so_pin":"` + soPIN + `"}`, wantCode: http.StatusNoContent},
		{name: "wrong PIN is refused", path: "/api/v1/barrier/seal", body: `{"so_pin":"wrong"}`, wantCode: http.StatusForbidden},
		{name: "wrong PIN is refused on the qrdb route", path: "/v1/barrier/seal", body: `{"so_pin":"wrong"}`, wantCode: http.StatusForbidden},
		{name: "missing PIN is refused", path: "/api/v1/barrier/seal", body: `{}`, wantCode: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []byte
			svc := &fakeBarrierService{sealFn: soPINCheckingSeal(soPIN, &got)}
			w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, tt.path, tt.body)
			if w.Code != tt.wantCode {
				t.Fatalf("expected %d, got %d: %s", tt.wantCode, w.Code, w.Body.String())
			}
			for _, b := range got {
				if b != 0 {
					t.Fatalf("handler must wipe the SO PIN after the call, got %q", got)
				}
			}
		})
	}
}

func TestHandleBarrierSeal_MalformedBody(t *testing.T) {
	svc := &fakeBarrierService{sealFn: func(context.Context, *service.BarrierSealRequest) error {
		t.Error("a malformed body must not reach the service")
		return nil
	}}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/seal", `{"so_pin":`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleBarrierSeal_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{sealFn: func(context.Context, *service.BarrierSealRequest) error { return errBarrierBoom }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/seal", "")
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

// =============================================================================
// Shamir initialize (validation + happy path)
// =============================================================================

func TestHandleBarrierShamirInitialize_OK(t *testing.T) {
	svc := &fakeBarrierService{
		initShamirFn: func(ctx context.Context, secret []byte, threshold, total int) (*qrdbtransport.BarrierInitializeShamirResponse, error) {
			return &qrdbtransport.BarrierInitializeShamirResponse{Threshold: threshold, TotalShares: total, ShareCount: total}, nil
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/shamir/initialize",
		`{"secret":"eA==","threshold":2,"total_shares":3}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["threshold"].(float64) != 2 || resp["total_shares"].(float64) != 3 || resp["share_count"].(float64) != 3 {
		t.Fatalf("unexpected shamir init body: %v", resp)
	}
	// Share-free contract: raw shares must never appear in the response body.
	if _, leaked := resp["shares"]; leaked {
		t.Fatalf("shares leaked in shamir init body: %v", resp)
	}
}

func TestHandleBarrierShamirInitialize_Validation(t *testing.T) {
	svc := &fakeBarrierService{}
	cases := []string{
		`{"secret":"eA==","threshold":0,"total_shares":3}`,
		`{"secret":"eA==","threshold":2,"total_shares":0}`,
		`{"secret":"eA==","threshold":4,"total_shares":3}`,
	}
	for _, body := range cases {
		w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/shamir/initialize", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %s: expected 400, got %d", body, w.Code)
		}
	}
}

func TestHandleBarrierShamirInitialize_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{
		initShamirFn: func(ctx context.Context, secret []byte, threshold, total int) (*qrdbtransport.BarrierInitializeShamirResponse, error) {
			return nil, errBarrierBoom
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/shamir/initialize",
		`{"secret":"eA==","threshold":2,"total_shares":3}`)
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

// =============================================================================
// Shamir unseal-share / unseal-shares
// =============================================================================

func TestHandleBarrierShamirUnsealShare_OK(t *testing.T) {
	svc := &fakeBarrierService{
		unsealWithShareFn: func(ctx context.Context, share string) (*qrdbtransport.BarrierUnsealShareResponse, error) {
			return &qrdbtransport.BarrierUnsealShareResponse{Required: 3, Submitted: 1, Complete: false}, nil
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/shamir/unseal-share", `{"share":"abc"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["required"].(float64) != 3 || resp["submitted"].(float64) != 1 || resp["complete"] != false {
		t.Fatalf("unexpected progress body: %v", resp)
	}
}

func TestHandleBarrierShamirUnsealShare_MissingShare(t *testing.T) {
	w := doBarrierReq(t, barrierServer(t, &fakeBarrierService{}), http.MethodPost, "/api/v1/barrier/shamir/unseal-share", `{"share":""}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleBarrierShamirUnsealShare_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{
		unsealWithShareFn: func(ctx context.Context, share string) (*qrdbtransport.BarrierUnsealShareResponse, error) {
			return nil, errBarrierBoom
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/shamir/unseal-share", `{"share":"abc"}`)
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

func TestHandleBarrierShamirUnsealShares_OK(t *testing.T) {
	svc := &fakeBarrierService{unsealWithSharesFn: func(ctx context.Context, shares []string) error { return nil }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/shamir/unseal-shares", `{"shares":["a","b"]}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", w.Code)
	}
}

func TestHandleBarrierShamirUnsealShares_Empty(t *testing.T) {
	w := doBarrierReq(t, barrierServer(t, &fakeBarrierService{}), http.MethodPost, "/api/v1/barrier/shamir/unseal-shares", `{"shares":[]}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleBarrierShamirUnsealShares_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{unsealWithSharesFn: func(ctx context.Context, shares []string) error { return errBarrierBoom }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/shamir/unseal-shares", `{"shares":["a","b"]}`)
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

// =============================================================================
// Rekey
// =============================================================================

func TestHandleBarrierRekey_OK(t *testing.T) {
	svc := &fakeBarrierService{
		rekeyFn: func(ctx context.Context, threshold, total int) (*qrdbtransport.BarrierRekeyResponse, error) {
			return &qrdbtransport.BarrierRekeyResponse{Threshold: threshold, TotalShares: total, ShareCount: total}, nil
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/rekey", `{"threshold":2,"total":3}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestHandleBarrierRekey_Validation(t *testing.T) {
	svc := &fakeBarrierService{}
	for _, body := range []string{
		`{"threshold":0,"total":3}`,
		`{"threshold":2,"total":0}`,
		`{"threshold":4,"total":3}`,
	} {
		w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/rekey", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %s: expected 400, got %d", body, w.Code)
		}
	}
}

func TestHandleBarrierRekey_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{
		rekeyFn: func(ctx context.Context, threshold, total int) (*qrdbtransport.BarrierRekeyResponse, error) {
			return nil, errBarrierBoom
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/rekey", `{"threshold":2,"total":3}`)
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

// =============================================================================
// Recovery generate / recover / delete / status
// =============================================================================

func TestHandleBarrierRecoveryGenerate_OK(t *testing.T) {
	svc := &fakeBarrierService{
		genRecoveryFn: func(ctx context.Context, threshold, total int) (*qrdbtransport.BarrierRecoveryKeysResponse, error) {
			return &qrdbtransport.BarrierRecoveryKeysResponse{Threshold: threshold, Total: total, ShareCount: total}, nil
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/recovery/generate", `{"threshold":2,"total":3}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["threshold"].(float64) != 2 || resp["total"].(float64) != 3 || resp["share_count"].(float64) != 3 {
		t.Fatalf("unexpected recovery body: %v", resp)
	}
	// Share-free contract: raw recovery keys must never appear in the response body.
	if _, leaked := resp["keys"]; leaked {
		t.Fatalf("recovery keys leaked in body: %v", resp)
	}
}

// TestHandleBarrier_ForwardsPINs pins Codex round-7 finding #1: each
// PIN-gated verb hands the decoded go-qrdb request, PINs and strategy
// included, to the barrier facade.
func TestHandleBarrier_ForwardsPINs(t *testing.T) {
	t.Run("initialize", func(t *testing.T) {
		svc := &fakeBarrierService{
			statusFn: func(context.Context) (*qrdbtransport.BarrierStatusResponse, error) {
				return &qrdbtransport.BarrierStatusResponse{Sealed: true, Strategy: "software"}, nil
			},
		}
		w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/initialize",
			`{"secret":"eA==","barrier_strategy":"software","so_pin":"so-1","user_pin":"user-1"}`)
		if w.Code >= 300 {
			t.Fatalf("expected 2xx, got %d", w.Code)
		}
		if svc.gotInit.SOPin != "so-1" || svc.gotInit.UserPin != "user-1" || svc.gotInit.BarrierStrategy != "software" {
			t.Fatalf("initialize request not forwarded: so=%q user=%q strategy=%q",
				svc.gotInit.SOPin, svc.gotInit.UserPin, svc.gotInit.BarrierStrategy)
		}
	})
	t.Run("shamir initialize", func(t *testing.T) {
		svc := &fakeBarrierService{}
		w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/shamir/initialize",
			`{"secret":"eA==","threshold":2,"total_shares":3,"so_pin":"so-2","user_pin":"user-2"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		got := svc.gotInitShamir
		if got.SOPin != "so-2" || got.UserPin != "user-2" || got.Threshold != 2 || got.TotalShares != 3 {
			t.Fatalf("shamir request not forwarded: %+v", got)
		}
	})
	t.Run("rekey", func(t *testing.T) {
		svc := &fakeBarrierService{}
		w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/rekey",
			`{"threshold":2,"total":3,"so_pin":"so-3"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		if svc.gotRekey.SOPin != "so-3" || svc.gotRekey.Threshold != 2 || svc.gotRekey.Total != 3 {
			t.Fatalf("rekey request not forwarded: %+v", svc.gotRekey)
		}
	})
	t.Run("recovery generate", func(t *testing.T) {
		svc := &fakeBarrierService{}
		w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/recovery/generate",
			`{"threshold":2,"total":3,"so_pin":"so-4"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		if svc.gotGenRecover.SOPin != "so-4" || svc.gotGenRecover.Threshold != 2 || svc.gotGenRecover.Total != 3 {
			t.Fatalf("recovery request not forwarded: %+v", svc.gotGenRecover)
		}
	})
}

func TestHandleBarrierRecoveryGenerate_Validation(t *testing.T) {
	svc := &fakeBarrierService{}
	for _, body := range []string{
		`{"threshold":0,"total":3}`,
		`{"threshold":2,"total":0}`,
		`{"threshold":5,"total":3}`,
	} {
		w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/recovery/generate", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %s: expected 400, got %d", body, w.Code)
		}
	}
}

func TestHandleBarrierRecoveryGenerate_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{
		genRecoveryFn: func(ctx context.Context, threshold, total int) (*qrdbtransport.BarrierRecoveryKeysResponse, error) {
			return nil, errBarrierBoom
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/recovery/generate", `{"threshold":2,"total":3}`)
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

func TestHandleBarrierRecoveryRecover_OK(t *testing.T) {
	svc := &fakeBarrierService{recoverWithKeysFn: func(ctx context.Context, keys []string) error { return nil }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/recovery/recover", `{"keys":["a","b"]}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", w.Code)
	}
}

func TestHandleBarrierRecoveryRecover_Empty(t *testing.T) {
	w := doBarrierReq(t, barrierServer(t, &fakeBarrierService{}), http.MethodPost, "/api/v1/barrier/recovery/recover", `{"keys":[]}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleBarrierRecoveryRecover_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{recoverWithKeysFn: func(ctx context.Context, keys []string) error { return errBarrierBoom }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/recovery/recover", `{"keys":["a","b"]}`)
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

func TestHandleBarrierRecoveryDelete_OK(t *testing.T) {
	svc := &fakeBarrierService{deleteRecoveryFn: func(ctx context.Context) error { return nil }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodDelete, "/api/v1/barrier/recovery", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", w.Code)
	}
}

func TestHandleBarrierRecoveryDelete_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{deleteRecoveryFn: func(ctx context.Context) error { return errBarrierBoom }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodDelete, "/api/v1/barrier/recovery", "")
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

func TestHandleBarrierRecoveryStatus_OK(t *testing.T) {
	svc := &fakeBarrierService{hasRecoveryFn: func(ctx context.Context) (bool, error) { return true, nil }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodGet, "/api/v1/barrier/recovery/status", "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["has_keys"] != true {
		t.Fatalf("unexpected recovery status body: %v", resp)
	}
	if _, ok := resp["has_recovery_keys"]; ok {
		t.Fatalf("has_recovery_keys is the MCP/gRPC field name, not REST's: %v", resp)
	}
}

// TestHandleBarrierRecoveryStatus_DecodesIntoQRDBTransportType pins the wire
// format to the client that actually reads it: go-qrdb's REST transport
// decodes GET /v1/barrier/recovery/status into
// qrdbtransport.BarrierHasRecoveryKeysResponse, whose field is tagged "has_keys".
// A mismatched key decodes to false for a barrier that HAS recovery keys —
// a wrong answer on a disaster-recovery precondition, not an error
// (go-quicbaas#991).
func TestHandleBarrierRecoveryStatus_DecodesIntoQRDBTransportType(t *testing.T) {
	svc := &fakeBarrierService{hasRecoveryFn: func(ctx context.Context) (bool, error) { return true, nil }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodGet, "/api/v1/barrier/recovery/status", "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var decoded qrdbtransport.BarrierHasRecoveryKeysResponse
	if err := json.Unmarshal(w.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !decoded.HasKeys {
		t.Fatalf("qrdb REST transport decoded HasKeys=false from %s", w.Body.String())
	}
}

func TestHandleBarrierRecoveryStatus_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{hasRecoveryFn: func(ctx context.Context) (bool, error) { return false, errBarrierBoom }}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodGet, "/api/v1/barrier/recovery/status", "")
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

// =============================================================================
// Root token
// =============================================================================

func TestHandleBarrierRootToken_OK(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339)
	svc := &fakeBarrierService{
		genRootTokenFn: func(ctx context.Context, shares []string) (*qrdbtransport.BarrierRootTokenResponse, error) {
			return &qrdbtransport.BarrierRootTokenResponse{Token: "deadbeef", CreatedAt: now}, nil
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/root-token", `{"shares":["a","b"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["token"] != "deadbeef" {
		t.Fatalf("unexpected root token body: %v", resp)
	}
	if _, ok := resp["created_at"]; !ok {
		t.Fatalf("expected created_at in body: %v", resp)
	}
}

func TestHandleBarrierRootToken_Empty(t *testing.T) {
	w := doBarrierReq(t, barrierServer(t, &fakeBarrierService{}), http.MethodPost, "/api/v1/barrier/root-token", `{"shares":[]}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleBarrierRootToken_ServiceError(t *testing.T) {
	svc := &fakeBarrierService{
		genRootTokenFn: func(ctx context.Context, shares []string) (*qrdbtransport.BarrierRootTokenResponse, error) {
			return nil, errBarrierBoom
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/root-token", `{"shares":["a"]}`)
	if w.Code < 500 {
		t.Fatalf("expected 5xx, got %d", w.Code)
	}
}

func TestHandleBarrierRootToken_ServesGoQrdbShape(t *testing.T) {
	want := qrdbtransport.BarrierRootTokenResponse{Token: "deadbeef", CreatedAt: "2026-01-01T00:00:00Z"}
	svc := &fakeBarrierService{
		genRootTokenFn: func(ctx context.Context, shares []string) (*qrdbtransport.BarrierRootTokenResponse, error) {
			resp := want
			return &resp, nil
		},
	}
	w := doBarrierReq(t, barrierServer(t, svc), http.MethodPost, "/api/v1/barrier/root-token", `{"shares":["a"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var got qrdbtransport.BarrierRootTokenResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v: %s", err, w.Body.String())
	}
	if got != want {
		t.Fatalf("root token body = %+v, want go-qrdb's %+v", got, want)
	}
}
