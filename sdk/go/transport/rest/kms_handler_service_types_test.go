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
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	kctypes "github.com/jeremyhahn/go-xkms/sdk/go"
)

func writeKMSTestJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func kmsTestGenerateKeyWire() kmsGenerateKeyWire {
	return kmsGenerateKeyWire{
		Key:       &kmsKeyHandleWire{KeyID: "key-1", Version: 1, Algorithm: "AES-256-GCM", Status: "enabled"},
		Metadata:  &kmsKeyMetadataWire{KeyID: "key-1", Algorithm: "AES-256-GCM", Version: 1},
		Timestamp: 1700000000,
	}
}

func checkKMSTestRoute(t *testing.T, r *http.Request, method, path string) {
	t.Helper()
	if r.Method != method {
		t.Errorf("expected %s, got %s", method, r.Method)
	}
	if r.URL.Path != path {
		t.Errorf("expected %s, got %s", path, r.URL.Path)
	}
}

func TestKMSRESTHandler_ServiceGenerateKey_ReachesServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkKMSTestRoute(t, r, http.MethodPost, "/api/v1/kms/keys")
		var body kmsGenerateKeyRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		if body.Name != "k1" {
			t.Errorf("unexpected name: %q", body.Name)
		}
		if body.KeyAttributes == nil {
			t.Errorf("key attributes missing")
		} else {
			if body.KeyAttributes.Algorithm != "AES-256-GCM" {
				t.Errorf("unexpected algorithm: %q", body.KeyAttributes.Algorithm)
			}
			if !reflect.DeepEqual(body.KeyAttributes.KeyUsage, []string{"encrypt"}) {
				t.Errorf("unexpected usage: %v", body.KeyAttributes.KeyUsage)
			}
			if !body.KeyAttributes.Exportable {
				t.Errorf("expected exportable")
			}
		}
		if body.Tags["a"] != "b" {
			t.Errorf("unexpected tags: %v", body.Tags)
		}
		writeKMSTestJSON(w, http.StatusCreated, kmsTestGenerateKeyWire())
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	defer tr.Close()

	result, err := tr.Request(context.Background(), "quicbaas.KMS", "GenerateKey", &service.GenerateKeyRequest{
		Name:          "k1",
		KeyAttributes: &kctypes.KeyAttributes{SymmetricAlgorithm: kctypes.SymmetricAES256GCM},
		Usage:         []service.KeyUsage{service.KeyUsageEncrypt},
		Exportable:    true,
		Tags:          map[string]string{"a": "b"},
	})
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}
	resp, ok := result.(*service.GenerateKeyResponse)
	if !ok {
		t.Fatalf("expected *service.GenerateKeyResponse, got %T", result)
	}
	if resp.Metadata == nil || resp.Metadata.KeyID != "key-1" {
		t.Errorf("unexpected metadata: %+v", resp.Metadata)
	}
}

func TestKMSRESTHandler_ServiceImportKey_CarriesExportable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkKMSTestRoute(t, r, http.MethodPost, "/api/v1/kms/keys/import")
		var body kmsImportKeyRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		if body.WrappingKeyID != "w1" {
			t.Errorf("unexpected wrapping key: %q", body.WrappingKeyID)
		}
		if body.KeyAttributes == nil || !body.KeyAttributes.Exportable || !body.KeyAttributes.DeletionProtection {
			t.Errorf("unexpected key attributes: %+v", body.KeyAttributes)
		}
		writeKMSTestJSON(w, http.StatusCreated, kmsTestGenerateKeyWire())
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	defer tr.Close()

	result, err := tr.Request(context.Background(), "quicbaas.KMS", "ImportKey", &service.ImportKeyRequest{
		KeyMaterial:        []byte{1},
		WrappingKeyID:      "w1",
		Name:               "imp",
		KeyAttributes:      &kctypes.KeyAttributes{SymmetricAlgorithm: kctypes.SymmetricAES256GCM, Exportable: true},
		DeletionProtection: true,
	})
	if err != nil {
		t.Fatalf("ImportKey failed: %v", err)
	}
	if _, ok := result.(*service.ImportKeyResponse); !ok {
		t.Fatalf("expected *service.ImportKeyResponse, got %T", result)
	}
}

func TestKMSRESTHandler_ServiceExportKey_ReachesServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkKMSTestRoute(t, r, http.MethodPost, "/api/v1/kms/keys/k1/export")
		var body service.ExportKeyRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		if body.WrappingAlgorithm != "AES-KWP" || body.Version != 2 {
			t.Errorf("unexpected body: %+v", body)
		}
		writeKMSTestJSON(w, http.StatusOK, kmsExportKeyWire{
			KeyID:             "k1",
			Version:           2,
			WrappedKey:        []byte{7, 7},
			WrappingKeyID:     "w1",
			WrappingAlgorithm: "AES-KWP",
			Format:            "raw",
			Timestamp:         1700000000,
		})
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	defer tr.Close()

	result, err := tr.Request(context.Background(), "quicbaas.KMS", "ExportKey", &service.ExportKeyRequest{
		KeyID:             "k1",
		WrappingKeyID:     "w1",
		WrappingAlgorithm: "AES-KWP",
		Version:           2,
	})
	if err != nil {
		t.Fatalf("ExportKey failed: %v", err)
	}
	resp, ok := result.(*service.ExportKeyResponse)
	if !ok {
		t.Fatalf("expected *service.ExportKeyResponse, got %T", result)
	}
	if !reflect.DeepEqual(resp.WrappedKey, []byte{7, 7}) {
		t.Errorf("unexpected wrapped key: %v", resp.WrappedKey)
	}
}

func TestKMSRESTHandler_ServiceUnwrapKey_ReachesServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkKMSTestRoute(t, r, http.MethodPost, "/api/v1/kms/keys/unwrap")
		var body service.UnwrapKeyRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		if body.Name != "u1" || !reflect.DeepEqual(body.WrappedKey, []byte{9}) {
			t.Errorf("unexpected body: %+v", body)
		}
		writeKMSTestJSON(w, http.StatusOK, kmsUnwrapKeyWire{
			KeyID:     "u-key",
			Version:   1,
			Algorithm: "AES-256-GCM",
			Status:    "enabled",
			Timestamp: 1700000000,
		})
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	defer tr.Close()

	result, err := tr.Request(context.Background(), "quicbaas.KMS", "UnwrapKey", &service.UnwrapKeyRequest{
		WrappedKey:        []byte{9},
		WrappingKeyID:     "w1",
		WrappingAlgorithm: "AES-KWP",
		Algorithm:         "AES-256-GCM",
		Name:              "u1",
	})
	if err != nil {
		t.Fatalf("UnwrapKey failed: %v", err)
	}
	resp, ok := result.(*service.UnwrapKeyResponse)
	if !ok {
		t.Fatalf("expected *service.UnwrapKeyResponse, got %T", result)
	}
	if resp.KeyID != "u-key" {
		t.Errorf("unexpected key ID: %q", resp.KeyID)
	}
}

func TestKMSRESTHandler_ServiceUpdateKeyStatus_ReachesServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkKMSTestRoute(t, r, http.MethodPut, "/api/v1/kms/keys/k1/status")
		var body kmsUpdateKeyStatusRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		if body.Status != string(service.KeyStatusDisabled) {
			t.Errorf("unexpected status: %q", body.Status)
		}
		writeKMSTestJSON(w, http.StatusOK, kmsUpdateKeyStatusWire{
			KeyID:     "k1",
			Status:    string(service.KeyStatusDisabled),
			Timestamp: 1700000000,
		})
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	defer tr.Close()

	result, err := tr.Request(context.Background(), "quicbaas.KMS", "UpdateKeyStatus", &service.UpdateKeyStatusRequest{
		KeyID:  "k1",
		Status: service.KeyStatusDisabled,
	})
	if err != nil {
		t.Fatalf("UpdateKeyStatus failed: %v", err)
	}
	resp, ok := result.(*service.UpdateKeyStatusResponse)
	if !ok {
		t.Fatalf("expected *service.UpdateKeyStatusResponse, got %T", result)
	}
	if resp.Status != service.KeyStatusDisabled {
		t.Errorf("unexpected status: %q", resp.Status)
	}
}

func TestKMSRESTHandler_ServiceExportKey_EmptyKeyIDRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	defer tr.Close()

	if _, err := tr.Request(context.Background(), "quicbaas.KMS", "ExportKey", &service.ExportKeyRequest{}); err == nil {
		t.Fatal("expected an error for an empty key ID")
	}
}

// A requested window must reach the server: dropped, the server would destroy
// a key the caller asked to keep for a time.
func TestKMSRESTHandler_ServiceDeleteKey_SendsPendingWindow(t *testing.T) {
	tests := []struct {
		name string
		req  interface{}
		want map[string]interface{}
	}{
		{"pointer", &service.DeleteKeyRequest{KeyID: "key-1", PendingWindowDays: 7}, map[string]interface{}{"pending_window_days": float64(7)}},
		{"value", service.DeleteKeyRequest{KeyID: "key-1", PendingWindowDays: 7}, map[string]interface{}{"pending_window_days": float64(7)}},
		{"value with force", service.DeleteKeyRequest{KeyID: "key-1", PendingWindowDays: -1, Force: true}, map[string]interface{}{"pending_window_days": float64(-1), "force": true}},
		{"force only", &service.DeleteKeyRequest{KeyID: "key-1", Force: true}, map[string]interface{}{"force": true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				checkKMSTestRoute(t, r, http.MethodDelete, "/api/v1/kms/keys/key-1")
				var body map[string]interface{}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode: %v", err)
				}
				if !reflect.DeepEqual(body, tt.want) {
					t.Errorf("body = %v, want %v", body, tt.want)
				}
				writeKMSTestJSON(w, http.StatusOK, kmsDeleteKeyWire{KeyID: "key-1", Status: "deleted"})
			}))
			defer server.Close()

			tr := newTestTransport(t, server)
			defer tr.Close()

			if _, err := tr.Request(context.Background(), "quicbaas.KMS", "DeleteKey", tt.req); err != nil {
				t.Fatalf("Request: %v", err)
			}
			if !called {
				t.Error("the server was not called")
			}
		})
	}
}

func TestKMSRESTHandler_ServiceSetKeyPolicy_ReachesServer(t *testing.T) {
	maxUsage := uint64(10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkKMSTestRoute(t, r, http.MethodPut, "/api/v1/kms/keys/k1/policy")
		var body service.SetKeyPolicyRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		if body.KeyID != "k1" {
			t.Errorf("unexpected key ID: %q", body.KeyID)
		}
		if body.Policy == nil {
			t.Fatalf("policy missing from the body")
		}
		if !reflect.DeepEqual(body.Policy.AllowedPrincipals, []string{"alice"}) {
			t.Errorf("unexpected allowed principals: %v", body.Policy.AllowedPrincipals)
		}
		if !reflect.DeepEqual(body.Policy.AllowedOperations, []service.KeyUsage{service.KeyUsageEncrypt}) {
			t.Errorf("unexpected allowed operations: %v", body.Policy.AllowedOperations)
		}
		if body.Policy.MaxUsageCount == nil || *body.Policy.MaxUsageCount != maxUsage {
			t.Errorf("unexpected max usage count: %v", body.Policy.MaxUsageCount)
		}
		if !body.Policy.RequireMFA {
			t.Errorf("require_mfa lost")
		}
		writeKMSTestJSON(w, http.StatusOK, kmsSetKeyPolicyWire{
			KeyID:         "k1",
			PolicyVersion: 3,
			Timestamp:     1700000000,
		})
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	defer tr.Close()

	result, err := tr.Request(context.Background(), "quicbaas.KMS", "SetKeyPolicy", &service.SetKeyPolicyRequest{
		KeyID: "k1",
		Policy: &service.KeyPolicy{
			KeyID:             "k1",
			AllowedOperations: []service.KeyUsage{service.KeyUsageEncrypt},
			AllowedPrincipals: []string{"alice"},
			MaxUsageCount:     &maxUsage,
			RequireMFA:        true,
		},
	})
	if err != nil {
		t.Fatalf("SetKeyPolicy failed: %v", err)
	}
	resp, ok := result.(*service.SetKeyPolicyResponse)
	if !ok {
		t.Fatalf("expected *service.SetKeyPolicyResponse, got %T", result)
	}
	if resp.KeyID != "k1" || resp.PolicyVersion != 3 {
		t.Errorf("unexpected response: %+v", resp)
	}
}

func TestKMSRESTHandler_ServiceSetKeyPolicy_RefusesMissingFields(t *testing.T) {
	tr := newTestTransport(t, httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	})))
	defer tr.Close()

	for name, req := range map[string]*service.SetKeyPolicyRequest{
		"no key ID": {Policy: &service.KeyPolicy{}},
		"no policy": {KeyID: "k1"},
	} {
		if _, err := tr.Request(context.Background(), "quicbaas.KMS", "SetKeyPolicy", req); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestKMSRESTHandler_ServiceUpdateKeyMetadata_ReachesServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkKMSTestRoute(t, r, http.MethodPut, "/api/v1/kms/keys/k1/metadata")
		var body kmsUpdateKeyMetadataRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		if body.Name == nil || *body.Name != "renamed" {
			t.Errorf("unexpected name: %v", body.Name)
		}
		// An explicitly empty description is a request to clear it, and
		// must reach the server as such.
		if body.Description == nil || *body.Description != "" {
			t.Errorf("unexpected description: %v", body.Description)
		}
		if !reflect.DeepEqual(body.Tags, map[string]string{"env": "prod"}) {
			t.Errorf("unexpected tags: %v", body.Tags)
		}
		if !reflect.DeepEqual(body.RemoveTags, []string{"old"}) {
			t.Errorf("unexpected remove_tags: %v", body.RemoveTags)
		}
		writeKMSTestJSON(w, http.StatusOK, kmsKeyMetadataEnvelopeWire{
			Metadata:  &kmsKeyMetadataWire{KeyID: "k1", Name: "renamed"},
			Timestamp: 1700000000,
		})
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	defer tr.Close()

	name, description := "renamed", ""
	result, err := tr.Request(context.Background(), "quicbaas.KMS", "UpdateKeyMetadata", &service.UpdateKeyMetadataRequest{
		KeyID:       "k1",
		Name:        &name,
		Description: &description,
		Tags:        map[string]string{"env": "prod"},
		RemoveTags:  []string{"old"},
	})
	if err != nil {
		t.Fatalf("UpdateKeyMetadata failed: %v", err)
	}
	resp, ok := result.(*service.UpdateKeyMetadataResponse)
	if !ok {
		t.Fatalf("expected *service.UpdateKeyMetadataResponse, got %T", result)
	}
	if resp.Metadata == nil || resp.Metadata.KeyID != "k1" || resp.Metadata.Name != "renamed" {
		t.Errorf("unexpected metadata: %+v", resp.Metadata)
	}
}

func TestKMSRESTHandler_ServiceUpdateKeyMetadata_EmptyKeyIDRefused(t *testing.T) {
	tr := newTestTransport(t, httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	})))
	defer tr.Close()

	if _, err := tr.Request(context.Background(), "quicbaas.KMS", "UpdateKeyMetadata", &service.UpdateKeyMetadataRequest{}); err == nil {
		t.Fatal("expected an error for an empty key ID")
	}
}

// TestKMSHandler_AcceptsServiceRequestTypes calls every key-addressed KMS
// method with its service request type and checks the route it reaches: none
// may be refused as "request is required".
func TestKMSHandler_AcceptsServiceRequestTypes(t *testing.T) {
	const base = "/api/v1/kms/keys/k1"
	cases := []struct {
		method string
		req    interface{}
		verb   string
		path   string
	}{
		{"GetKey", &service.GetKeyRequest{KeyID: "k1"}, http.MethodGet, base},
		{"RotateKey", &service.RotateKeyRequest{KeyID: "k1"}, http.MethodPost, base + "/rotate"},
		{"DeleteKey", &service.DeleteKeyRequest{KeyID: "k1"}, http.MethodDelete, base},
		{"ExportKey", &service.ExportKeyRequest{KeyID: "k1", WrappingKeyID: "kek"}, http.MethodPost, base + "/export"},
		{"UpdateKeyStatus", &service.UpdateKeyStatusRequest{KeyID: "k1", Status: service.KeyStatusDisabled}, http.MethodPut, base + "/status"},
		{"ListKeyVersions", &service.ListKeyVersionsRequest{KeyID: "k1"}, http.MethodGet, base + "/versions"},
		{"SetKeyPolicy", &service.SetKeyPolicyRequest{KeyID: "k1", Policy: &service.KeyPolicy{KeyID: "k1"}}, http.MethodPut, base + "/policy"},
		{"GetKeyPolicy", &service.GetKeyPolicyRequest{KeyID: "k1"}, http.MethodGet, base + "/policy"},
		{"RevokeKey", &service.RevokeKeyRequest{KeyID: "k1", Reason: "test"}, http.MethodPost, base + "/revoke"},
		{"GetPublicKey", &service.GetPublicKeyRequest{KeyID: "k1"}, http.MethodGet, base + "/public"},
		{"GetKeyMetadata", &service.GetKeyMetadataRequest{KeyID: "k1"}, http.MethodGet, base + "/metadata"},
		{"UpdateKeyMetadata", &service.UpdateKeyMetadataRequest{KeyID: "k1", Tags: map[string]string{"a": "b"}}, http.MethodPut, base + "/metadata"},
		{"SetKeyRotationPolicy", &service.SetKeyRotationPolicyRequest{KeyID: "k1", Policy: &service.RotationPolicy{Enabled: true}}, http.MethodPut, base + "/rotation-policy"},
		{"GetKeyRotationPolicy", &service.GetKeyRotationPolicyRequest{KeyID: "k1"}, http.MethodGet, base + "/rotation-policy"},
		{"DeleteKeyRotationPolicy", &service.DeleteKeyRotationPolicyRequest{KeyID: "k1"}, http.MethodDelete, base + "/rotation-policy"},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			var hits []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits = append(hits, r.Method+" "+r.URL.Path)
				writeKMSTestJSON(w, http.StatusOK, map[string]interface{}{"key_id": "k1"})
			}))
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			if _, err := tr.Request(context.Background(), "quicbaas.KMS", tc.method, tc.req); err != nil {
				t.Fatalf("%s with %T failed: %v", tc.method, tc.req, err)
			}
			want := []string{tc.verb + " " + tc.path}
			if !reflect.DeepEqual(hits, want) {
				t.Errorf("%s reached %v, want %v", tc.method, hits, want)
			}
		})
	}
}
