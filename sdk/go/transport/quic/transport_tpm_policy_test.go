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

package quic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// TestTPMPolicy_QUIC_ListReachesGoXKMSRoute proves the QUIC transport carries
// the TPM-policy verbs over the REST dialect: TPMPolicyList reaches the
// go-xkms route and decodes into the typed response.
func TestTPMPolicy_QUIC_ListReachesGoXKMSRoute(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []string
	)
	addr, shutdown := startTestHTTP3Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"policies":[{"name":"policy-a"}]}`))
	}))
	defer shutdown()

	tr, err := New(testTransportConfig(t, addr))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer tr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := tr.Request(ctx, "quicbaas.TPMPolicy", "TPMPolicyList",
		&xkmstransport.TPMPolicyListRequest{TenantID: "tenant-a"})
	if err != nil {
		t.Fatalf("TPMPolicyList: %v", err)
	}
	resp, ok := result.(*xkmstransport.TPMPolicyListResponse)
	if !ok || len(resp.Policies) != 1 || resp.Policies[0].Name != "policy-a" {
		t.Fatalf("TPMPolicyList result %#v", result)
	}

	mu.Lock()
	sent := append([]string(nil), requests...)
	mu.Unlock()
	want := "GET /api/v1/xkms/tpm/policies?tenant_id=tenant-a"
	if len(sent) != 1 || sent[0] != want {
		t.Fatalf("server saw %v, want [%s]", sent, want)
	}
}

// TestTPMPolicy_QUIC_UpdateReachesGoXKMSRoute proves TPMPolicyUpdate posts the
// tenant and name to the go-xkms update route once, that the updated policy
// comes back with its branches and PCR values, and that a refusal is an error
// without a policy.
func TestTPMPolicy_QUIC_UpdateReachesGoXKMSRoute(t *testing.T) {
	want := &xkmstransport.TPMPolicy{
		Name:     "policy-a",
		TenantID: "tenant-a",
		Branches: []xkmstransport.TPMPolicyBranch{{
			Conditions: []xkmstransport.TPMPolicyCondition{{
				Type:      "pcr",
				Bank:      "sha256",
				PCRs:      []uint{0, 7},
				PCRValues: map[uint]string{0: "aa11", 7: "bb22"},
				PCRDigest: "cc33",
			}},
			Approved: true,
		}},
		Approved: true,
		Epoch:    3,
	}
	policyJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("encode policy: %v", err)
	}

	tests := []struct {
		name    string
		status  int
		body    []byte
		want    *xkmstransport.TPMPolicy
		wantErr bool
	}{
		{name: "updated", status: http.StatusOK, body: policyJSON, want: want},
		{name: "not found", status: http.StatusNotFound, body: []byte(`{"error":"policy not found"}`), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			type seenRequest struct {
				line    string
				body    []byte
				readErr error
			}
			var (
				mu       sync.Mutex
				requests []seenRequest
			)
			addr, shutdown := startTestHTTP3Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, readErr := io.ReadAll(r.Body)
				mu.Lock()
				requests = append(requests, seenRequest{line: r.Method + " " + r.URL.RequestURI(), body: body, readErr: readErr})
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write(tt.body)
			}))
			defer shutdown()

			tr, err := New(testTransportConfig(t, addr))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer tr.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, err := tr.Request(ctx, "quicbaas.TPMPolicy", "TPMPolicyUpdate",
				&xkmstransport.TPMPolicyRequest{TenantID: "tenant-a", Name: "policy-a"})

			mu.Lock()
			sent := append([]seenRequest(nil), requests...)
			mu.Unlock()
			wantLine := "POST /api/v1/xkms/tpm/policies/policy-a/update"
			if len(sent) != 1 || sent[0].line != wantLine {
				t.Fatalf("server saw %+v, want one request [%s]", sent, wantLine)
			}
			if sent[0].readErr != nil {
				t.Fatalf("read request body: %v", sent[0].readErr)
			}
			var body xkmstransport.TPMPolicyRequest
			if err := json.Unmarshal(sent[0].body, &body); err != nil {
				t.Fatalf("decode request body %q: %v", sent[0].body, err)
			}
			if body.TenantID != "tenant-a" || body.Name != "policy-a" {
				t.Fatalf("server got request %+v, want tenant-a and policy-a", body)
			}

			if tt.wantErr {
				if err == nil {
					t.Fatal("TPMPolicyUpdate: got no error")
				}
				if policy, ok := result.(*xkmstransport.TPMPolicy); result != nil && (!ok || policy != nil) {
					t.Fatalf("TPMPolicyUpdate returned %#v with its error, want no policy", result)
				}
				return
			}
			if err != nil {
				t.Fatalf("TPMPolicyUpdate: %v", err)
			}
			got, ok := result.(*xkmstransport.TPMPolicy)
			if !ok {
				t.Fatalf("response is %T, want *TPMPolicy", result)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("policy = %+v, want %+v", got, tt.want)
			}
		})
	}
}
