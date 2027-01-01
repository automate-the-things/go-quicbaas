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

package iam

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

func isInternal(err error) bool { return errors.Code(err) == errors.CodeInternal }

func TestAppClient_ValidateClient_ReadsTheAnswer(t *testing.T) {
	outage := errors.NewUnavailable("test", "down")
	cases := map[string]struct {
		resp    interface{}
		err     error
		valid   bool
		wantErr func(error) bool
	}{
		"typed valid":           {resp: &ValidateClientResponse{Valid: true}, valid: true},
		"typed refusal":         {resp: &ValidateClientResponse{}},
		"map valid":             {resp: map[string]interface{}{"valid": true}, valid: true},
		"map refusal":           {resp: map[string]interface{}{"valid": false}},
		"map without an answer": {resp: map[string]interface{}{}, wantErr: isInternal},
		"no response":           {wantErr: isInternal},
		"unexpected response":   {resp: "yes", wantErr: isInternal},
		"transport error":       {err: outage, wantErr: func(err error) bool { return err == error(outage) }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			client := NewAppClient(&mockTransport{requestFunc: func(_ context.Context, service, method string, req interface{}) (interface{}, error) {
				if service != appServiceName || method != "ValidateClient" {
					t.Errorf("called %s/%s", service, method)
				}
				sent, ok := req.(*validateClientRequest)
				if !ok || sent.ClientID != "c1" || sent.ClientSecret != "s1" {
					t.Errorf("sent %#v", req)
				}
				return tc.resp, tc.err
			}})
			valid, err := client.ValidateClient(context.Background(), "c1", "s1")
			if valid != tc.valid {
				t.Errorf("valid = %v, want %v", valid, tc.valid)
			}
			if tc.wantErr == nil && err != nil {
				t.Errorf("error = %v, want none", err)
			}
			if tc.wantErr != nil && (err == nil || !tc.wantErr(err)) {
				t.Errorf("error = %v is not the expected one", err)
			}
		})
	}
}

func TestAppClient_ValidateClient_RequiresBothArguments(t *testing.T) {
	client := NewAppClient(&mockTransport{requestFunc: func(context.Context, string, string, interface{}) (interface{}, error) {
		t.Error("an incomplete call must not be sent")
		return nil, nil
	}})
	for _, pair := range [][2]string{{"", "s1"}, {"c1", ""}} {
		if valid, err := client.ValidateClient(context.Background(), pair[0], pair[1]); valid || !errors.IsInvalidInput(err) {
			t.Errorf("%q: valid=%v err=%v, want invalid input", pair, valid, err)
		}
	}
}

func TestApplication_EnabledFromWire(t *testing.T) {
	for wire, want := range map[string]bool{
		`{"client_id":"c1"}`:                  true,
		`{"client_id":"c1","disabled":false}`: true,
		`{"client_id":"c1","disabled":true}`:  false,
		`{"client_id":"c1","enabled":false}`:  false,
		`{"client_id":"c1","enabled":true}`:   true,
	} {
		var app Application
		if err := json.Unmarshal([]byte(wire), &app); err != nil {
			t.Fatalf("%s: %v", wire, err)
		}
		if app.Enabled != want || app.ClientID != "c1" {
			t.Errorf("%s: enabled=%v client=%q, want enabled=%v", wire, app.Enabled, app.ClientID, want)
		}
		encoded, err := json.Marshal(app)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var again Application
		if err := json.Unmarshal(encoded, &again); err != nil || again.Enabled != want {
			t.Errorf("%s: round trip enabled=%v err=%v, want %v", wire, again.Enabled, err, want)
		}
	}
	if err := json.Unmarshal([]byte(`{"client_id":1}`), &Application{}); err == nil {
		t.Error("a mistyped field must be an error")
	}
}
