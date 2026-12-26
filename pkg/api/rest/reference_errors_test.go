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

package rest

import (
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	quicbaaserrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// Every responder a reference-checked save answers through maps the two
// reference errors the same way, with the reference error's own message even
// when it wraps a store error of its own.
func TestReferenceErrorsMapOnEveryResponder(t *testing.T) {
	sealed := &quicbaaserrors.QBError{Code: quicbaaserrors.ErrInternal, Op: "secrets.GetSecret", Err: stderrors.New("barrier sealed")}
	errs := []struct {
		name    string
		err     error
		status  int
		code    string
		message string
	}{
		{"not found", &quicbaaserrors.ReferenceNotFoundError{Field: "forge.token_secret_ref", Kind: quicbaaserrors.ReferenceKindSecret, Ref: "tok"},
			http.StatusBadRequest, referenceNotFoundCode, `forge.token_secret_ref: secret "tok" does not exist`},
		{"unavailable", &quicbaaserrors.ReferenceUnavailableError{Field: "forge.token_secret_ref", Kind: quicbaaserrors.ReferenceKindSecret, Ref: "tok", Err: sealed},
			http.StatusServiceUnavailable, referenceUnavailableCode, `forge.token_secret_ref: secret "tok" cannot be verified`},
	}
	responders := map[string]func(http.ResponseWriter, *http.Request, error){
		"sdlc":          respondSDLCError,
		"project":       handleProjectError,
		"orchestrator":  handleOrchestratorError,
		"objectstorage": (&Server{}).handleObjectStorageError,
	}
	for responderName, respond := range responders {
		for _, tc := range errs {
			t.Run(responderName+"/"+tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				respond(w, httptest.NewRequest(http.MethodPost, "/", nil), tc.err)
				if w.Code != tc.status {
					t.Fatalf("status = %d, want %d", w.Code, tc.status)
				}
				var body ErrorResponse
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode: %v", err)
				}
				if body.Code != tc.code || body.Error != tc.message {
					t.Fatalf("body = %+v, want code %q message %q", body, tc.code, tc.message)
				}
			})
		}
	}
}

// The object storage admin service returns a backend's reference error inside
// a QBError whose code is the transports' mapping; REST answers the
// reference error itself.
func TestObjectStorageError_WrappedReference(t *testing.T) {
	sealed := stderrors.New("barrier sealed")
	errs := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not found", &quicbaaserrors.QBError{Code: quicbaaserrors.ErrInvalidInput, Op: "admin.resolveBackendSecrets",
			Err: &quicbaaserrors.ReferenceNotFoundError{Field: "accessKey_secret_ref", Kind: quicbaaserrors.ReferenceKindSecret, Ref: "s3/id"}},
			http.StatusBadRequest, referenceNotFoundCode},
		{"unavailable", &quicbaaserrors.QBError{Code: quicbaaserrors.ErrUnavailable, Op: "admin.resolveBackendSecrets",
			Err: &quicbaaserrors.ReferenceUnavailableError{Field: "accessKey_secret_ref", Kind: quicbaaserrors.ReferenceKindSecret, Ref: "s3/id", Err: sealed}},
			http.StatusServiceUnavailable, referenceUnavailableCode},
	}
	for _, tc := range errs {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			(&Server{}).handleObjectStorageError(w, httptest.NewRequest(http.MethodPost, "/", nil), tc.err)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			var body ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if body.Code != tc.code {
				t.Fatalf("code = %q, want %q", body.Code, tc.code)
			}
			if !strings.Contains(body.Error, "accessKey_secret_ref") {
				t.Fatalf("message %q does not name the setting", body.Error)
			}
			if strings.Contains(w.Body.String(), "barrier sealed") {
				t.Fatalf("body %q holds the store's own message", w.Body.String())
			}
		})
	}
}

// A denied secret read is no outage: it answers 403, which a client does not
// retry.
func TestObjectStorageError_DeniedSecretRead(t *testing.T) {
	for _, code := range []quicbaaserrors.ErrorCode{quicbaaserrors.ErrForbidden, quicbaaserrors.ErrCrossTenantAccess} {
		w := httptest.NewRecorder()
		(&Server{}).handleObjectStorageError(w, httptest.NewRequest(http.MethodPost, "/", nil),
			&quicbaaserrors.QBError{Code: code, Op: "admin.resolveBackendSecrets", Err: stderrors.New("reading the secret was denied")})
		if w.Code != http.StatusForbidden {
			t.Fatalf("%v: status = %d, want %d", code, w.Code, http.StatusForbidden)
		}
		if strings.Contains(w.Body.String(), referenceUnavailableCode) {
			t.Fatalf("%v: body %q answers as an outage", code, w.Body.String())
		}
	}
}

// Anything else falls through to the responder's own mapping.
func TestRespondReferenceError_IgnoresOtherErrors(t *testing.T) {
	w := httptest.NewRecorder()
	if respondReferenceError(w, httptest.NewRequest(http.MethodPost, "/", nil), &service.ProjectInvalidError{Field: "name"}) {
		t.Fatal("a non-reference error was answered as one")
	}
	if w.Body.Len() != 0 {
		t.Fatal("a non-reference error wrote a response")
	}
}
