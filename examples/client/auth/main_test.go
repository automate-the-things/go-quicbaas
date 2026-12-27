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

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

const testToken = "secret-bearer-token"

var errRefused = errors.New("refused by the server")

// fakeAuth answers the calls the example makes and fails the one named by
// failing. It records the calls in order.
type fakeAuth struct {
	quicbaas.AuthClient
	failing string
	tenant  string
	tokens  []string
	calls   []string
}

func (f *fakeAuth) call(name string) error {
	f.calls = append(f.calls, name)
	if f.failing == name {
		return errRefused
	}
	return nil
}

func (f *fakeAuth) ListProviders(_ context.Context, tenantID string) (*service.AuthListProvidersResponse, error) {
	f.tenant = tenantID
	if err := f.call("ListProviders"); err != nil {
		return nil, err
	}
	return &service.AuthListProvidersResponse{Providers: []service.AuthProvider{{ID: "provider-7"}}}, nil
}

func (f *fakeAuth) ValidateToken(_ context.Context, token string) (*service.TokenClaims, error) {
	f.tokens = append(f.tokens, token)
	if err := f.call("ValidateToken"); err != nil {
		return nil, err
	}
	return &service.TokenClaims{Valid: true, UserID: "user-31"}, nil
}

func (f *fakeAuth) IntrospectToken(_ context.Context, token string) (*service.TokenIntrospection, error) {
	f.tokens = append(f.tokens, token)
	if err := f.call("IntrospectToken"); err != nil {
		return nil, err
	}
	return &service.TokenIntrospection{Active: true, JTI: "jti-52"}, nil
}

func (f *fakeAuth) ListSessions(context.Context) (*service.AuthListSessionsResponse, error) {
	if err := f.call("ListSessions"); err != nil {
		return nil, err
	}
	return &service.AuthListSessionsResponse{Sessions: []service.AuthSession{{ID: "session-64"}}}, nil
}

func (f *fakeAuth) GetOpenIDConfiguration(context.Context) (*service.OpenIDConfiguration, error) {
	if err := f.call("GetOpenIDConfiguration"); err != nil {
		return nil, err
	}
	return &service.OpenIDConfiguration{Issuer: "https://issuer.example"}, nil
}

func (f *fakeAuth) GetJWKS(context.Context) (*service.JWKS, error) {
	if err := f.call("GetJWKS"); err != nil {
		return nil, err
	}
	return &service.JWKS{Keys: []service.JWK{{KID: "key-85", KTY: "EC"}}}, nil
}

// steps lists the calls in order, each with a text only its result prints.
var steps = []struct {
	call       string
	result     string
	needsToken bool
}{
	{"ListProviders", "provider-7", false},
	{"ValidateToken", "user-31", true},
	{"IntrospectToken", "jti-52", true},
	{"ListSessions", "session-64", true},
	{"GetOpenIDConfiguration", "https://issuer.example", false},
	{"GetJWKS", "key-85", false},
}

func TestRun_PrintsWhatTheServerAnswered(t *testing.T) {
	fake := &fakeAuth{}
	var out bytes.Buffer
	if err := run(context.Background(), fake, "acme", testToken, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, s := range steps {
		if !strings.Contains(out.String(), s.result) {
			t.Errorf("output lacks %q, the answer of %s", s.result, s.call)
		}
	}
	if fake.tenant != "acme" {
		t.Errorf("listed the providers of tenant %q, want acme", fake.tenant)
	}
	for _, token := range fake.tokens {
		if token != testToken {
			t.Errorf("sent token %q, want the one given", token)
		}
	}
	if strings.Contains(out.String(), testToken) {
		t.Error("output holds the token")
	}
}

func TestRun_StopsAtTheFailedCall(t *testing.T) {
	for i, s := range steps {
		t.Run(s.call, func(t *testing.T) {
			fake := &fakeAuth{failing: s.call}
			var out bytes.Buffer
			err := run(context.Background(), fake, "default", testToken, &out)
			if !errors.Is(err, errRefused) {
				t.Fatalf("run = %v, want the error of %s", err, s.call)
			}
			if err.Error() == errRefused.Error() {
				t.Errorf("error %q does not say which step failed", err)
			}
			if len(fake.calls) != i+1 {
				t.Errorf("calls = %v, want none after %s", fake.calls, s.call)
			}
			for _, later := range steps[i:] {
				if strings.Contains(out.String(), later.result) {
					t.Errorf("output holds %q though %s did not succeed", later.result, later.call)
				}
			}
			if strings.Contains(out.String(), "Example Complete") {
				t.Error("output says the example completed")
			}
		})
	}
}

func TestRun_WithoutToken(t *testing.T) {
	fake := &fakeAuth{}
	var out bytes.Buffer
	if err := run(context.Background(), fake, "default", "", &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, s := range steps {
		if got := strings.Contains(out.String(), s.result); got == s.needsToken {
			t.Errorf("output holds the answer of %s: %v, want %v", s.call, got, !s.needsToken)
		}
	}
	for _, want := range []string{"were not run", "quicbaas auth login"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if len(fake.tokens) != 0 {
		t.Errorf("made %d token calls without a token", len(fake.tokens))
	}
}
