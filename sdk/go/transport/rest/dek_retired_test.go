// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package rest

import (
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
