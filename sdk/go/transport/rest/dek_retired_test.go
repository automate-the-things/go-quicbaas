// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package rest

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// TestMapToEndpoint_NoPathAddressedDEKRoute checks the KMS endpoint mapping
// names no route of the retired path-addressed DEK surface (row #1653, R4):
// each former verb maps like any unknown KMS method.
func TestMapToEndpoint_NoPathAddressedDEKRoute(t *testing.T) {
	tr := newMappingTransport(t)
	for _, method := range []string{
		"CreateDEK", "GetDEK", "ListDEKs", "RotateDEK", "DeleteDEK", "GetDEKStatus",
		"SetDefaultDEK", "SetDEKSafety", "ClearDEKSafety", "StartReencryption", "GetReencryptionProgress",
	} {
		path, verb := tr.mapToEndpoint("KMS", method)
		if want := "/api/v1/kms/" + strings.ToLower(method); path != want || verb != http.MethodPost {
			t.Errorf("KMS/%s maps to %s %s, want the unknown-method mapping POST %s", method, verb, path, want)
		}
	}
}

// TestRequest_NoPathAddressedDEKRoute sends each former verb of the retired
// path-addressed DEK service through Transport.Request and checks that what
// reaches the server is never a path of the retired surface (row #1653, R4).
func TestRequest_NoPathAddressedDEKRoute(t *testing.T) {
	const retired = "/api/v1/kms/deks"
	for _, method := range []string{
		"CreateDEK", "GetDEK", "ListDEKs", "RotateDEK", "DeleteDEK", "GetDEKStatus",
		"SetDefaultDEK", "SetDEKSafety", "ClearDEKSafety", "StartReencryption", "GetReencryptionProgress",
	} {
		t.Run(method, func(t *testing.T) {
			c, rec := newCredentialServer(t, nil)
			req := map[string]string{"name": "k1", "path": "k1"}
			if _, err := c.t.Request(context.Background(), "quicbaas.DEK", method, req); err != nil {
				t.Fatalf("Request: %v", err)
			}

			rec.mu.Lock()
			defer rec.mu.Unlock()
			if len(rec.seen) == 0 {
				t.Fatal("no request reached the server, so the test proves nothing")
			}
			for _, seen := range rec.seen {
				_, path, _ := strings.Cut(seen, " ")
				if path == retired || strings.HasPrefix(path, retired+"/") {
					t.Errorf("quicbaas.DEK/%s was sent to the retired route %s", method, seen)
				}
			}
		})
	}
}
