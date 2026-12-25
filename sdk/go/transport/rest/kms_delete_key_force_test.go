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
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

// A forced delete carries force in the request body; any other delete sends
// no body.
func TestKMSDeleteKey_SendsForce(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		gotBody = body
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"key_id":"k1","status":"pending_deletion","timestamp":1700000000}`))
	}))
	defer server.Close()
	tr := newTestTransport(t, server)

	cases := []struct {
		name      string
		req       interface{}
		wantForce bool
	}{
		{"Forced", &service.DeleteKeyRequest{KeyID: "k1", Force: true}, true},
		{"NotForced", &service.DeleteKeyRequest{KeyID: "k1"}, false},
		{"KeyIDOnly", &kmsKeyIDReq{KeyID: "k1"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotMethod, gotPath, gotBody = "", "", nil
			if _, err := tr.Request(context.Background(), "KMS", "DeleteKey", tc.req); err != nil {
				t.Fatalf("DeleteKey: %v", err)
			}
			if gotMethod != http.MethodDelete || gotPath != "/api/v1/kms/keys/k1" {
				t.Errorf("request = %s %s, want DELETE /api/v1/kms/keys/k1", gotMethod, gotPath)
			}
			if !tc.wantForce {
				if len(gotBody) != 0 {
					t.Errorf("body = %q, want none", gotBody)
				}
				return
			}
			var body struct {
				Force bool `json:"force"`
			}
			if err := json.Unmarshal(gotBody, &body); err != nil {
				t.Fatalf("body %q is not JSON: %v", gotBody, err)
			}
			if !body.Force {
				t.Errorf("body = %q, want force true", gotBody)
			}
		})
	}
}
