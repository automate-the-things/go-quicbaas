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
	"context"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestAppClient_ValidateCredentials checks what the client sends and how it
// reads each answer: only an explicit verdict is a verdict, and a failure is
// an error, a refused login included.
func TestAppClient_ValidateCredentials(t *testing.T) {
	const secret = "sk_do_not_repeat"
	tests := []struct {
		name    string
		answer  interface{}
		err     error
		want    bool
		wantErr func(error) bool
	}{
		{name: "typed valid", answer: &ValidateCredentialsResponse{Valid: true}, want: true},
		{name: "typed not valid", answer: &ValidateCredentialsResponse{}},
		{name: "map valid", answer: map[string]interface{}{"valid": true}, want: true},
		{name: "map not valid", answer: map[string]interface{}{"valid": false}},
		{name: "map without a verdict", answer: map[string]interface{}{"status": "ok"}, wantErr: errors.IsServerError},
		{name: "no answer", answer: nil, wantErr: errors.IsServerError},
		{name: "answer of another type", answer: "true", wantErr: errors.IsServerError},
		{name: "refused login", err: errors.NewUnauthorized("test", "login refused"), wantErr: errors.IsUnauthorized},
		{name: "server not reachable", err: errors.NewUnavailable("test", "no connection"), wantErr: errors.IsUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewAppClient(&mockTransport{
				requestFunc: func(_ context.Context, service, method string, req interface{}) (interface{}, error) {
					if service != appServiceName || method != "ValidateCredentials" {
						t.Errorf("called %s/%s, want %s/ValidateCredentials", service, method, appServiceName)
					}
					want := validateCredentialsRequest{TenantID: "acme", ClientID: "c1", ClientSecret: secret}
					if got, ok := req.(*validateCredentialsRequest); !ok || *got != want {
						t.Errorf("request is %T with other fields than the call's", req)
					}
					return tt.answer, tt.err
				},
			})
			valid, err := client.ValidateCredentials(context.Background(), "acme", "c1", secret)
			if valid != tt.want {
				t.Errorf("valid = %v, want %v", valid, tt.want)
			}
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("ValidateCredentials: %v", err)
				}
				return
			}
			if err == nil || !tt.wantErr(err) {
				t.Fatalf("got error %v of another kind", err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Error("the error text repeats the client secret")
			}
		})
	}
}

// TestAppClient_ValidateCredentials_InvalidInput checks an incomplete call is
// refused before anything is sent.
func TestAppClient_ValidateCredentials_InvalidInput(t *testing.T) {
	client := NewAppClient(&mockTransport{
		requestFunc: func(context.Context, string, string, interface{}) (interface{}, error) {
			t.Error("an incomplete call was sent")
			return nil, nil
		},
	})
	var noContext context.Context
	for _, tt := range []struct {
		name                         string
		ctx                          context.Context
		tenantID, clientID, secretID string
	}{
		{"nil context", noContext, "acme", "c1", "s"},
		{"no tenant", context.Background(), "", "c1", "s"},
		{"no client ID", context.Background(), "acme", "", "s"},
		{"no secret", context.Background(), "acme", "c1", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			valid, err := client.ValidateCredentials(tt.ctx, tt.tenantID, tt.clientID, tt.secretID)
			if valid || !errors.IsInvalidInput(err) {
				t.Fatalf("got %v, %v, want false and an invalid input error", valid, err)
			}
		})
	}
}
