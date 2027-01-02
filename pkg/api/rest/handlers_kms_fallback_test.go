//go:build rest

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC

package rest

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

// Without the KMS service nothing keeps the protection of a key, so a key that
// asks for it is not made.
func TestKMSFallback_ProtectedKeyIsNotMade(t *testing.T) {
	const attrs = `"name":"guarded","key_attributes":{"algorithm":"AES-256-GCM","key_usage":["encrypt"],"deletion_protection":true}`
	tests := map[string]struct {
		handler func(*Server) http.HandlerFunc
		body    string
	}{
		"generate": {
			handler: func(s *Server) http.HandlerFunc { return s.HandleGenerateKey },
			body:    `{` + attrs + `}`,
		},
		"import": {
			handler: func(s *Server) http.HandlerFunc { return s.HandleImportKey },
			body:    `{"key_material":"bWF0ZXJpYWw=","wrapping_key_id":"w",` + attrs + `}`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			server, mockService, cleanup := setupMockServer(t)
			defer cleanup()
			mgr := &MockKMSManager{}
			mgr.On("GenerateKey", mock.Anything, mock.Anything).Return(&kms.KeyMetadata{}, nil).Maybe()
			mockService.DisableKMS = true
			mockService.On("KMSManager").Return(mgr).Maybe()

			w := httptest.NewRecorder()
			tt.handler(server)(w, httptest.NewRequest(http.MethodPost, "/api/v1/kms/keys", strings.NewReader(tt.body)))

			assert.Equal(t, http.StatusNotImplemented, w.Code)
			assert.Contains(t, w.Body.String(), "needs the KMS service")
			assert.Empty(t, mgr.Calls, "a refused creation reached the manager")
		})
	}
}

// The manager cannot say whether an ordinary key was meant to be protected.
func TestKMSFallback_DeleteNeedsForce(t *testing.T) {
	server, mockService, cleanup := setupMockServer(t)
	defer cleanup()
	mgr := &MockKMSManager{}
	mgr.On("GetKey", mock.Anything, "guarded-key").Return(&kms.KeyMetadata{}, nil)
	mgr.On("DisableKey", mock.Anything, "guarded-key").Return(nil).Maybe()
	mgr.On("DeleteKey", mock.Anything, "guarded-key").Return(nil)
	mockService.DisableKMS = true
	mockService.On("KMSManager").Return(mgr)

	for _, body := range []string{"", `{"force":false}`} {
		w := deleteKeyRequest(server, "", body)
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), "set force to delete it")
	}
	mgr.AssertNotCalled(t, "DisableKey", mock.Anything, mock.Anything)
	mgr.AssertNotCalled(t, "DeleteKey", mock.Anything, mock.Anything)

	assert.Equal(t, http.StatusOK, deleteKeyRequest(server, "", `{"force":true}`).Code)
	mgr.AssertCalled(t, "DeleteKey", mock.Anything, "guarded-key")
}

func TestHandleDeleteKey_WindowRange(t *testing.T) {
	for _, days := range []int{-2147483648, 2147483647} {
		n := strconv.Itoa(days)
		for _, request := range [][2]string{
			{"?pending_window_days=" + n, ""},
			{"", `{"force":true,"pending_window_days":` + n + `}`},
		} {
			server, mockService, cleanup := setupMockServer(t)
			mockService.DisableKMS = true
			mockService.On("KMSManager").Return(&MockKMSManager{})
			assert.Equal(t, http.StatusNotImplemented, deleteKeyRequest(server, request[0], request[1]).Code, "window %s", n)
			cleanup()
		}
	}
}
