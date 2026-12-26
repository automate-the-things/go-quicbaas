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
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	stderrors "errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/dynamicsecrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/kms"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorageadmin"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/parameterstore"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	sshclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/ssh"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// bodySecret is the secret every row of TestBodySecretCalls_REST carries in
// its body or URL.
const bodySecret = "body-value"

// bodySecretCall is one REST call whose secret is in its body or URL.
type bodySecretCall struct {
	name    string
	service string
	method  string
	req     func() interface{}
}

func bodySecretCalls() []bodySecretCall {
	mfa := func(extra map[string]interface{}) func() interface{} {
		return func() interface{} {
			m := map[string]interface{}{"tenant_id": "t1", "user_id": "u1"}
			for k, v := range extra {
				m[k] = v
			}
			return m
		}
	}
	invite := func() interface{} {
		return map[string]interface{}{"tenant_id": "t1", "token": bodySecret, "credential": "c", "cert_pem": "p"}
	}
	return []bodySecretCall{
		{name: "RefreshToken", service: authServicePrefix, method: "RefreshToken",
			req: func() interface{} { return map[string]interface{}{"refresh_token": bodySecret} }},
		{name: "IntrospectToken", service: authServicePrefix, method: "IntrospectToken",
			req: func() interface{} { return &service.IntrospectTokenRequest{Token: bodySecret} }},
		{name: "FinishLogin", service: authServicePrefix, method: "FinishLogin",
			req: func() interface{} {
				return &qrdbtransport.FinishLoginRequest{SessionID: bodySecret, Signature: []byte("sig")}
			}},
		{name: "MFA.CompleteEnrollment", service: iamMFAServicePrefix, method: "CompleteEnrollment",
			req: mfa(map[string]interface{}{"enrollment_id": "e1", "code": bodySecret})},
		{name: "MFA.CompleteMFAEnrollment", service: iamMFAServicePrefix, method: "CompleteMFAEnrollment",
			req: mfa(map[string]interface{}{"enrollment_id": "e1", "code": bodySecret})},
		{name: "MFA.BeginChallenge", service: iamMFAServicePrefix, method: "BeginChallenge",
			req: mfa(map[string]interface{}{"session_token": bodySecret})},
		{name: "MFA.VerifyChallenge", service: iamMFAServicePrefix, method: "VerifyChallenge",
			req: mfa(map[string]interface{}{"challenge_id": "c1", "code": bodySecret})},
		{name: "Identity.LinkIdentity", service: iamIdentityServicePrefix, method: "LinkIdentity",
			req: mfa(map[string]interface{}{"provider_id": "p1", "access_token": bodySecret})},
		{name: "Federation.CreateProvider", service: iamFederationServicePrefix, method: "CreateProvider",
			req: func() interface{} {
				return map[string]interface{}{"tenant_id": "t1", "name": "idp", "client_secret": bodySecret}
			}},
		{name: "Federation.UpdateProvider", service: iamFederationServicePrefix, method: "UpdateProvider",
			req: func() interface{} {
				return map[string]interface{}{"tenant_id": "t1", "provider_id": "p1", "client_secret": bodySecret}
			}},
		{name: "App.ValidateCredentials", service: iamAppServicePrefix, method: "ValidateCredentials",
			req: func() interface{} {
				return map[string]interface{}{"tenant_id": "t1", "client_id": "c1", "client_secret": bodySecret}
			}},
		{name: "Invite.GetInvite", service: iamInviteServicePrefix, method: "GetInvite", req: invite},
		{name: "Invite.ActivateFIDO2Begin", service: iamInviteServicePrefix, method: "ActivateFIDO2Begin", req: invite},
		{name: "Invite.ActivateFIDO2Finish", service: iamInviteServicePrefix, method: "ActivateFIDO2Finish", req: invite},
		{name: "Invite.ActivatePIV", service: iamInviteServicePrefix, method: "ActivatePIV", req: invite},
		{name: "FIDO2.FinishAuthentication", service: "quicbaas.FIDO2", method: "FinishAuthentication",
			req: func() interface{} {
				return &xkmstransport.FinishAuthenticationRequest{SessionID: "s1", AssertionJSON: `{"a":"` + bodySecret + `"}`}
			}},
		{name: "FIDO2.FinishRegistration", service: "quicbaas.FIDO2", method: "FinishRegistration",
			req: func() interface{} {
				return &xkmstransport.FinishRegistrationRequest{SessionID: "s1", AttestationJSON: `{"a":"` + bodySecret + `"}`}
			}},
		{name: "Secrets.Store", service: "quicbaas.Secrets", method: "Store",
			req: func() interface{} { return &secrets.StoreSecretRequest{Path: "app/value", Raw: []byte(bodySecret)} }},
		{name: "Secrets.Rotate", service: "quicbaas.Secrets", method: "Rotate",
			req: func() interface{} {
				return &secrets.RotateSecretRequest{SecretID: "s1", NewData: []byte(bodySecret)}
			}},
		{name: "Account.Create", service: "quicbaas.Account", method: "Create",
			req: func() interface{} {
				return &account.CreateAccountRequest{TenantID: "t1", Provider: "claude",
					Credential: &account.Credential{AccessToken: bodySecret}}
			}},
		{name: "Account.RotateCredential", service: "quicbaas.Account", method: "RotateCredential",
			req: func() interface{} {
				return &account.RotateCredentialRequest{TenantID: "t1", AccountID: "a1",
					Credential: &account.Credential{AccessToken: bodySecret}}
			}},
		{name: "SSH.ImportKey", service: sshclient.ServiceName, method: sshclient.MethodImportKey,
			req: func() interface{} {
				return &sshclient.ImportKeyRequest{Scope: "user", Owner: "alice", Name: "laptop", PEM: []byte(bodySecret)}
			}},
		{name: "KMS.ImportKey", service: "quicbaas.KMS", method: "ImportKey",
			req: func() interface{} { return &kms.ImportKeyRequest{Name: "k1", KeyMaterial: []byte(bodySecret)} }},
		{name: "DynamicSecrets.CreateRole", service: "quicbaas.DynamicSecrets", method: "CreateRole",
			req: func() interface{} {
				return &dynamicsecrets.CreateRoleRequest{Name: "r1", GeneratorType: "postgres",
					Config: map[string]string{"password": bodySecret}}
			}},
		{name: "ObjectStorageAdmin.CreateBackend", service: "quicbaas.ObjectStorageAdmin", method: "CreateBackend",
			req: func() interface{} {
				return &objectstorageadmin.CreateBackendRequest{Name: "b1", Config: map[string]string{"secret_key": bodySecret}}
			}},
		{name: "ObjectStorageAdmin.UpdateBackend", service: "quicbaas.ObjectStorageAdmin", method: "UpdateBackend",
			req: func() interface{} {
				return &objectstorageadmin.UpdateBackendRequest{Name: "b1", Config: map[string]string{"secret_key": bodySecret}}
			}},
		{name: "ParameterStore.SetParameter", service: "quicbaas.ParameterStore", method: "SetParameter",
			req: func() interface{} {
				return &parameterstore.SetParameterRequest{Path: "/app/value", Value: []byte(bodySecret)}
			}},
		{name: "ParameterStore.SetParameters", service: "quicbaas.ParameterStore", method: "SetParameters",
			req: func() interface{} {
				return &parameterstore.SetParametersRequest{Parameters: []*parameterstore.SetParameterRequest{
					{Path: "/app/value", Value: []byte(bodySecret)}}}
			}},
	}
}

// secretRecorder records every request a test server receives (health
// probes excepted), with its URL and body.
type secretRecorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *secretRecorder) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.seen = append(r.seen, req.URL.RequestURI()+" "+string(body))
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}
}

func (r *secretRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seen)
}

// sawSecret reports whether a recorded request carried bodySecret, as text
// or as the base64 a []byte field travels in.
func (r *secretRecorder) sawSecret() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.seen {
		if strings.Contains(s, bodySecret) || strings.Contains(s, base64.StdEncoding.EncodeToString([]byte(bodySecret))) {
			return true
		}
	}
	return false
}

// bodySecretRedirectServer answers every request but health probes with status
// to location(srv, r).
func bodySecretRedirectServer(status int, location func(*httptest.Server, *http.Request) string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, location(srv, r), status)
	}))
	return srv
}

// bodySecretTLSTransport is a REST transport on srv that trusts every
// server given, with no retry and no bearer.
func bodySecretTLSTransport(t *testing.T, srv *httptest.Server, trusted []*httptest.Server, opts ...Option) *Transport {
	t.Helper()
	pool := x509.NewCertPool()
	for _, s := range append([]*httptest.Server{srv}, trusted...) {
		pool.AddCert(s.Certificate())
	}
	tr, err := New(&transport.Config{
		Address:    srv.URL,
		TLSConfig:  &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		MaxRetries: 0,
	}, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

func bodySecretPlainTransport(t *testing.T, srv *httptest.Server, opts ...Option) *Transport {
	t.Helper()
	tr, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0}, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

func bodySecretCtx() context.Context {
	return transport.ContextWithTenant(context.Background(), "t1")
}

func assertBodySecretRefused(t *testing.T, err, sentinel error) {
	t.Helper()
	if !stderrors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	if got := errors.Code(err); got != errors.CodeForbidden {
		t.Fatalf("code = %v, want CodeForbidden: %v", got, err)
	}
}

func assertNotRefused(t *testing.T, err error) {
	t.Helper()
	if stderrors.Is(err, transport.ErrInsecureRedirect) || stderrors.Is(err, ErrPlaintextBearer) {
		t.Fatalf("call refused: %v", err)
	}
}

// sameHostHop sends the redirect back to the same server, marking the hop
// so the server answers it instead of redirecting again.
func sameHostHop(srv *httptest.Server, r *http.Request) string {
	u := *r.URL
	q := u.Query()
	q.Set("hop", "1")
	u.RawQuery = q.Encode()
	return srv.URL + u.RequestURI()
}

// TestBodySecretCalls_REST pins that a REST call whose secret is in its body
// or URL, with no bearer configured, gets the refusals of a credential
// header: no redirect to http or another host, no plaintext without the
// opt-in (#3153).
func TestBodySecretCalls_REST(t *testing.T) {
	for _, call := range bodySecretCalls() {
		t.Run(call.name, func(t *testing.T) {
			for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
				t.Run("https to http "+http.StatusText(status), func(t *testing.T) {
					target := &secretRecorder{}
					plain := httptest.NewServer(target.handler())
					defer plain.Close()
					front := bodySecretRedirectServer(status, func(_ *httptest.Server, r *http.Request) string {
						return plain.URL + r.URL.RequestURI()
					})
					defer front.Close()
					tr := bodySecretTLSTransport(t, front, nil)
					_, err := tr.Request(bodySecretCtx(), call.service, call.method, call.req())
					assertBodySecretRefused(t, err, transport.ErrInsecureRedirect)
					if n := target.count(); n != 0 {
						t.Fatalf("the http target received %d requests, want 0", n)
					}
				})
				t.Run("other https host "+http.StatusText(status), func(t *testing.T) {
					target := &secretRecorder{}
					other := httptest.NewTLSServer(target.handler())
					defer other.Close()
					front := bodySecretRedirectServer(status, func(_ *httptest.Server, r *http.Request) string {
						return other.URL + r.URL.RequestURI()
					})
					defer front.Close()
					tr := bodySecretTLSTransport(t, front, []*httptest.Server{other})
					_, err := tr.Request(bodySecretCtx(), call.service, call.method, call.req())
					assertBodySecretRefused(t, err, transport.ErrInsecureRedirect)
					if n := target.count(); n != 0 {
						t.Fatalf("the other host received %d requests, want 0", n)
					}
				})
			}
			t.Run("plain http without opt-in", func(t *testing.T) {
				rec := &secretRecorder{}
				srv := httptest.NewServer(rec.handler())
				defer srv.Close()
				tr := bodySecretPlainTransport(t, srv)
				_, err := tr.Request(bodySecretCtx(), call.service, call.method, call.req())
				assertBodySecretRefused(t, err, ErrPlaintextBearer)
				if n := rec.count(); n != 0 {
					t.Fatalf("the server received %d requests, want 0", n)
				}
			})
			t.Run("plain http with opt-in", func(t *testing.T) {
				rec := &secretRecorder{}
				srv := httptest.NewServer(rec.handler())
				defer srv.Close()
				tr := bodySecretPlainTransport(t, srv, WithInsecurePlaintextCredentials())
				_, err := tr.Request(bodySecretCtx(), call.service, call.method, call.req())
				assertNotRefused(t, err)
				if !rec.sawSecret() {
					t.Fatalf("the server did not receive the secret: err = %v", err)
				}
			})
			t.Run("same host https 307 followed", func(t *testing.T) {
				rec := &secretRecorder{}
				var srv *httptest.Server
				srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/health" && r.URL.Query().Get("hop") == "" {
						http.Redirect(w, r, sameHostHop(srv, r), http.StatusTemporaryRedirect)
						return
					}
					rec.handler()(w, r)
				}))
				defer srv.Close()
				tr := bodySecretTLSTransport(t, srv, nil)
				_, err := tr.Request(bodySecretCtx(), call.service, call.method, call.req())
				assertNotRefused(t, err)
				if !rec.sawSecret() {
					t.Fatalf("the redirect target did not receive the request: err = %v", err)
				}
			})
		})
	}
}

// TestBodySecretCalls_ReadsAreNotMarked pins that a read, whose request
// carries no secret, keeps working over plain http without the opt-in.
func TestBodySecretCalls_ReadsAreNotMarked(t *testing.T) {
	for _, read := range []struct {
		service, method string
		call            func(context.Context, *Transport) error
	}{
		{"quicbaas.Secrets", "Get", func(ctx context.Context, tr *Transport) error {
			_, err := secrets.NewClient(tr).Get(ctx, "app/value")
			return err
		}},
		{"quicbaas.ParameterStore", "GetParameter", func(ctx context.Context, tr *Transport) error {
			_, err := parameterstore.NewClient(tr).GetParameter(ctx, &parameterstore.GetParameterRequest{Path: "/app/value"})
			return err
		}},
	} {
		t.Run(read.service+" "+read.method, func(t *testing.T) {
			if requestCarriesBodySecret(read.service, read.method) {
				t.Fatal("the read is marked as carrying a secret")
			}
			rec := &secretRecorder{}
			srv := httptest.NewServer(rec.handler())
			defer srv.Close()
			err := read.call(bodySecretCtx(), bodySecretPlainTransport(t, srv))
			assertNotRefused(t, err)
			if n := rec.count(); n != 1 {
				t.Fatalf("the server received %d requests, want 1: err = %v", n, err)
			}
		})
	}
}

// TestBodySecretClients_REST pins the same refusals for the barrier and
// ceremony client calls that carry a passphrase or a share (#3153).
func TestBodySecretClients_REST(t *testing.T) {
	secret := []byte(bodySecret)
	calls := map[string]func(context.Context, *Transport) error{
		"BarrierEnableEncryption": func(ctx context.Context, tr *Transport) error {
			_, err := tr.Barrier().BarrierEnableEncryption(ctx, &qrdbtransport.BarrierEnableEncryptionRequest{
				Strategy: "passphrase", Passphrase: secret})
			return err
		},
		"ShamirSealVote": func(ctx context.Context, tr *Transport) error {
			_, err := tr.Barrier().ShamirSealVote(ctx, &qrdbtransport.ShamirSealVoteRequest{Share: bodySecret})
			return err
		},
		"CeremonyEnrollExternalOfficer": func(ctx context.Context, tr *Transport) error {
			_, err := tr.Ceremony().CeremonyEnrollExternalOfficer(ctx, &qrdbtransport.EnrollExternalOfficerRequest{
				Username: "officer", ShareIndex: 1, AuthFactor: "piv", PubKeyPEM: "public", ShareBytes: secret})
			return err
		},
		"CeremonyClaimShareComplete": func(ctx context.Context, tr *Transport) error {
			_, err := tr.Ceremony().CeremonyClaimShareComplete(ctx, &qrdbtransport.CeremonyClaimShareCompleteRequest{
				CustodianID: "c1", ChallengeID: "ch1", FactorResponse: secret})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Run("plain http without opt-in", func(t *testing.T) {
				rec := &secretRecorder{}
				srv := httptest.NewServer(rec.handler())
				defer srv.Close()
				assertBodySecretRefused(t, call(bodySecretCtx(), bodySecretPlainTransport(t, srv)), ErrPlaintextBearer)
				if n := rec.count(); n != 0 {
					t.Fatalf("the server received %d requests, want 0", n)
				}
			})
			t.Run("plain http with opt-in", func(t *testing.T) {
				rec := &secretRecorder{}
				srv := httptest.NewServer(rec.handler())
				defer srv.Close()
				err := call(bodySecretCtx(), bodySecretPlainTransport(t, srv, WithInsecurePlaintextCredentials()))
				if err != nil {
					t.Fatalf("call: %v", err)
				}
				if !rec.sawSecret() {
					t.Fatal("the server did not receive the secret")
				}
			})
			for _, hop := range []struct {
				name  string
				start func(http.Handler) *httptest.Server
			}{
				{"307 to http", httptest.NewServer},
				{"307 to another https host", httptest.NewTLSServer},
			} {
				t.Run(hop.name, func(t *testing.T) {
					target := &secretRecorder{}
					other := hop.start(target.handler())
					defer other.Close()
					front := bodySecretRedirectServer(http.StatusTemporaryRedirect, func(_ *httptest.Server, r *http.Request) string {
						return other.URL + r.URL.RequestURI()
					})
					defer front.Close()
					var trusted []*httptest.Server
					if other.TLS != nil {
						trusted = append(trusted, other)
					}
					err := call(bodySecretCtx(), bodySecretTLSTransport(t, front, trusted))
					assertBodySecretRefused(t, err, transport.ErrInsecureRedirect)
					if n := target.count(); n != 0 {
						t.Fatalf("the redirect target received %d requests, want 0", n)
					}
				})
			}
		})
	}
}

// TestInviteErrorsNameNoToken pins that no error of an invite call, whose
// URL holds the invite token, names the token, at any depth of the error
// (#3153).
func TestInviteErrorsNameNoToken(t *testing.T) {
	const token = "walnut"
	check := func(t *testing.T, tr *Transport, method string, sentinel error) {
		t.Helper()
		_, err := tr.Request(bodySecretCtx(), iamInviteServicePrefix, method,
			map[string]interface{}{"tenant_id": "t1", "token": token, "credential": "c", "cert_pem": "p"})
		if err == nil {
			t.Fatal("the call succeeded")
		}
		if sentinel != nil && !stderrors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
		for e := err; e != nil; e = stderrors.Unwrap(e) {
			if strings.Contains(e.Error(), token) {
				t.Fatalf("%T names the token: %v", e, e)
			}
		}
	}
	for _, method := range []string{"GetInvite", "ActivateFIDO2Begin", "ActivateFIDO2Finish", "ActivatePIV"} {
		t.Run(method, func(t *testing.T) {
			t.Run("plain http", func(t *testing.T) {
				srv := httptest.NewServer((&secretRecorder{}).handler())
				defer srv.Close()
				check(t, bodySecretPlainTransport(t, srv), method, ErrPlaintextBearer)
			})
			for name, start := range map[string]func(http.Handler) *httptest.Server{
				"307 to http":               httptest.NewServer,
				"307 to another https host": httptest.NewTLSServer,
			} {
				t.Run(name, func(t *testing.T) {
					other := start((&secretRecorder{}).handler())
					defer other.Close()
					front := bodySecretRedirectServer(http.StatusTemporaryRedirect, func(_ *httptest.Server, r *http.Request) string {
						if !strings.Contains(r.URL.Path, token) {
							t.Errorf("the request path %s lacks the token", r.URL.Path)
						}
						return other.URL + r.URL.RequestURI()
					})
					defer front.Close()
					check(t, bodySecretTLSTransport(t, front, nil), method, transport.ErrInsecureRedirect)
				})
			}
			t.Run("closed server", func(t *testing.T) {
				srv := httptest.NewTLSServer((&secretRecorder{}).handler())
				tr := bodySecretTLSTransport(t, srv, nil)
				srv.Close()
				check(t, tr, method, nil)
			})
		})
	}
}
