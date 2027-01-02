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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const testJWKSURI = "https://client.example/jwks.json"

// newClientCert makes a self-signed client certificate valid from notBefore to
// notAfter.
func newClientCert(t *testing.T, cn string, notBefore, notAfter time.Time) (*ecdsa.PrivateKey, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	return key, cert
}

// validClientCert makes a self-signed client certificate that is valid now.
func validClientCert(t *testing.T, cn string) *x509.Certificate {
	t.Helper()
	_, cert := newClientCert(t, cn, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	return cert
}

// jwksOf returns the JWK Set that carries each certificate in x5c.
func jwksOf(t *testing.T, certs ...*x509.Certificate) string {
	t.Helper()
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{}}
	for _, cert := range certs {
		set.Keys = append(set.Keys, jose.JSONWebKey{Key: cert.PublicKey, Certificates: []*x509.Certificate{cert}})
	}
	return marshalJWKS(t, set)
}

func marshalJWKS(t *testing.T, set jose.JSONWebKeySet) string {
	t.Helper()
	raw, err := json.Marshal(set)
	if err != nil {
		t.Fatalf("marshal JWK Set: %v", err)
	}
	return string(raw)
}

// selfSignedOptions registers a client_credentials client of the method
// self_signed_tls_client_auth.
func selfSignedOptions(jwks, jwksURI string) RegisterAppOptions {
	return RegisterAppOptions{
		Name:                    "svc",
		GrantTypes:              []string{GrantTypeClientCredentials},
		TokenEndpointAuthMethod: AuthMethodSelfSignedTLSClientAuth,
		JWKS:                    jwks,
		JWKSURI:                 jwksURI,
	}
}

// registerSelfSigned registers a self-signed client and returns its storage.
func registerSelfSigned(t *testing.T, jwks, jwksURI string) (*AppManager, AppStorage, *Application) {
	t.Helper()
	storage := NewMemoryStorage()
	mgr := NewAppManager(storage, nil, withAppAdminGrants())
	app, err := mgr.RegisterApp(context.Background(), "tenant-1", selfSignedOptions(jwks, jwksURI))
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	return mgr, storage, app
}

// requireNoApps fails when a refused registration stored an application.
func requireNoApps(t *testing.T, mgr *AppManager) {
	t.Helper()
	apps, err := mgr.ListApps(context.Background(), "tenant-1", ListOptions{})
	if err != nil {
		t.Fatalf("ListApps: %v", err)
	}
	if len(apps) != 0 {
		t.Fatalf("refused registrations stored %d apps", len(apps))
	}
}

func TestRegisterApp_SelfSignedWithJWKS(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cert := validClientCert(t, "client")
	jwks := jwksOf(t, cert)

	mgr, storage, app := registerSelfSigned(t, jwks, "")
	stored, err := mgr.GetAppInTenant(ctx, "tenant-1", app.ClientID)
	if err != nil {
		t.Fatalf("GetAppInTenant: %v", err)
	}
	if stored.JWKS != jwks || stored.JWKSURI != "" || stored.MTLSCertThumbprint != "" {
		t.Fatalf("stored jwks = %q, jwks_uri = %q, pin = %q", stored.JWKS, stored.JWKSURI, stored.MTLSCertThumbprint)
	}
	if _, err := NewSelfSignedClientAuth(storage).AuthenticateClient(ctx, cert, app.ClientID); err != nil {
		t.Fatalf("AuthenticateClient with the registered certificate: %v", err)
	}
}

func TestRegisterApp_SelfSignedWithJWKSURI(t *testing.T) {
	t.Parallel()
	mgr, _, app := registerSelfSigned(t, "", testJWKSURI)
	stored, err := mgr.GetAppInTenant(context.Background(), "tenant-1", app.ClientID)
	if err != nil {
		t.Fatalf("GetAppInTenant: %v", err)
	}
	if stored.JWKSURI != testJWKSURI || stored.JWKS != "" {
		t.Fatalf("stored jwks = %q, jwks_uri = %q", stored.JWKS, stored.JWKSURI)
	}
}

// TestRegisterApp_SelfSignedWithoutCertificateRefused proves the method is
// refused without a certificate, and that a set which would never let the
// client in is refused when it is registered, not when the client logs in.
func TestRegisterApp_SelfSignedWithoutCertificateRefused(t *testing.T) {
	t.Parallel()
	mgr := NewAppManager(NewMemoryStorage(), nil)
	key, cert := newClientCert(t, "client", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))

	cases := map[string]struct {
		jwks string
		want error
	}{
		"no set":       {"", ErrMTLSThumbprintRequired},
		"not JSON":     {"x", ErrAppJWKSInvalid},
		"no keys":      {`{}`, ErrAppJWKSInvalid},
		"empty set":    {jwksOf(t), ErrAppJWKSInvalid},
		"malformed":    {`{"keys":[{"kty":"EC"}]}`, ErrAppJWKSInvalid},
		"key alone":    {marshalJWKS(t, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey}}}), ErrAppJWKSInvalid},
		"one key bare": {marshalJWKS(t, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: cert.PublicKey, Certificates: []*x509.Certificate{cert}}, {Key: &key.PublicKey}}}), ErrAppJWKSInvalid},
		"private key":  {marshalJWKS(t, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key, Certificates: []*x509.Certificate{cert}}}}), ErrAppJWKSInvalid},
		"too large":    {jwksOf(t, cert) + strings.Repeat(" ", clientKeySetMaxBytes), ErrAppJWKSInvalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := mgr.RegisterApp(context.Background(), "tenant-1", selfSignedOptions(tc.jwks, ""))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			assertInvalidInput(t, err)
		})
	}
	requireNoApps(t, mgr)
}

func TestRegisterApp_JWKSAndURIRefused(t *testing.T) {
	t.Parallel()
	mgr := NewAppManager(NewMemoryStorage(), nil)
	_, err := mgr.RegisterApp(context.Background(), "tenant-1",
		selfSignedOptions(jwksOf(t, validClientCert(t, "client")), testJWKSURI))
	if !errors.Is(err, ErrAppJWKSAndURI) {
		t.Fatalf("err = %v, want ErrAppJWKSAndURI", err)
	}
	requireNoApps(t, mgr)
}

func TestRegisterApp_JWKSWithAnotherMethodRefused(t *testing.T) {
	t.Parallel()
	mgr := NewAppManager(NewMemoryStorage(), nil)
	jwks := jwksOf(t, validClientCert(t, "client"))
	for _, method := range []string{"", AuthMethodClientSecretBasic, AuthMethodClientSecretPost, AuthMethodTLSClientAuth} {
		for _, opts := range []RegisterAppOptions{selfSignedOptions(jwks, ""), selfSignedOptions("", testJWKSURI)} {
			opts.TokenEndpointAuthMethod = method
			_, err := mgr.RegisterApp(context.Background(), "tenant-1", opts)
			var refused *AppKeySetMethodError
			if !errors.As(err, &refused) {
				t.Fatalf("method %q: err = %v, want AppKeySetMethodError", method, err)
			}
			assertInvalidInput(t, err)
		}
	}
	requireNoApps(t, mgr)
}

func TestRegisterApp_JWKSURIMustBeHTTPS(t *testing.T) {
	t.Parallel()
	mgr := NewAppManager(NewMemoryStorage(), nil)
	for _, uri := range []string{
		"http://client.example/jwks.json",
		"client.example/jwks.json",
		"https:///jwks.json",
		"https://user:pass@client.example/jwks.json",
		"https://client.example/jwks.json#keys",
		"https://client.example/%zz",
		"https://client.example/" + strings.Repeat("a", clientKeySetURIMaxLength),
	} {
		_, err := mgr.RegisterApp(context.Background(), "tenant-1", selfSignedOptions("", uri))
		if !errors.Is(err, ErrAppJWKSURIInvalid) {
			t.Fatalf("jwks_uri %.60q: err = %v, want ErrAppJWKSURIInvalid", uri, err)
		}
	}
	requireNoApps(t, mgr)
}

func TestSelfSignedAuth_AnyRegisteredCertificate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first, second := validClientCert(t, "first"), validClientCert(t, "second")
	_, storage, app := registerSelfSigned(t, jwksOf(t, first, second), "")

	auth := NewSelfSignedClientAuth(storage)
	for _, cert := range []*x509.Certificate{first, second} {
		got, err := auth.AuthenticateClient(ctx, cert, app.ClientID)
		if err != nil {
			t.Fatalf("%s: %v", cert.Subject.CommonName, err)
		}
		if got.ClientID != app.ClientID {
			t.Fatalf("client = %q, want %q", got.ClientID, app.ClientID)
		}
	}
}

// TestSelfSignedAuth_OtherCertificateRefused proves a certificate that is not
// in the set is refused, a new certificate of the same key and name included.
func TestSelfSignedAuth_OtherCertificateRefused(t *testing.T) {
	t.Parallel()
	registered := validClientCert(t, "client")
	_, storage, app := registerSelfSigned(t, jwksOf(t, registered), "")

	other := validClientCert(t, "client")
	_, err := NewSelfSignedClientAuth(storage).AuthenticateClient(context.Background(), other, app.ClientID)
	if !errors.Is(err, ErrMTLSThumbprintMismatch) {
		t.Fatalf("err = %v, want ErrMTLSThumbprintMismatch", err)
	}
}

// TestSelfSignedAuth_ExpiredCertificateRefused proves a registered certificate
// is refused outside its validity period, from a set and from a stored pin.
func TestSelfSignedAuth_ExpiredCertificateRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()
	_, expired := newClientCert(t, "expired", now.Add(-2*time.Hour), now.Add(-time.Hour))
	_, future := newClientCert(t, "future", now.Add(time.Hour), now.Add(2*time.Hour))

	for _, cert := range []*x509.Certificate{expired, future} {
		_, storage, app := registerSelfSigned(t, jwksOf(t, cert), "")
		_, err := NewSelfSignedClientAuth(storage).AuthenticateClient(ctx, cert, app.ClientID)
		if !errors.Is(err, ErrMTLSCertOutsideValidity) {
			t.Fatalf("%s from the set: err = %v, want ErrMTLSCertOutsideValidity", cert.Subject.CommonName, err)
		}

		pinned := &Application{ClientID: "pinned", TenantID: "tenant-1",
			TokenEndpointAuthMethod: AuthMethodSelfSignedTLSClientAuth, MTLSCertThumbprint: CertThumbprintS256(cert)}
		if err := storage.CreateApp(ctx, pinned); err != nil {
			t.Fatalf("CreateApp: %v", err)
		}
		if _, err := NewSelfSignedClientAuth(storage).AuthenticateClient(ctx, cert, pinned.ClientID); !errors.Is(err, ErrMTLSCertOutsideValidity) {
			t.Fatalf("%s from the pin: err = %v, want ErrMTLSCertOutsideValidity", cert.Subject.CommonName, err)
		}
	}
}

// TestSelfSignedAuth_StoredThumbprintKeepsWorking proves an application stored
// with a pinned thumbprint and no set still authenticates with the pinned
// certificate, and that registering a set ends the pin in the same write.
func TestSelfSignedAuth_StoredThumbprintKeepsWorking(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	storage := NewMemoryStorage()
	mgr := NewAppManager(storage, nil, withAppAdminGrants())
	pinned, next := validClientCert(t, "pinned"), validClientCert(t, "next")
	if err := storage.CreateApp(ctx, &Application{ClientID: "legacy", TenantID: "tenant-1", Name: "legacy",
		TokenEndpointAuthMethod: AuthMethodSelfSignedTLSClientAuth, MTLSCertThumbprint: CertThumbprintS256(pinned)}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}

	auth := NewSelfSignedClientAuth(storage)
	if _, err := auth.AuthenticateClient(ctx, pinned, "legacy"); err != nil {
		t.Fatalf("the pinned certificate: %v", err)
	}

	jwks := jwksOf(t, next)
	updated, err := mgr.UpdateAppInTenant(ctx, "tenant-1", "legacy", UpdateAppOptions{JWKS: &jwks})
	if err != nil {
		t.Fatalf("UpdateAppInTenant: %v", err)
	}
	if updated.MTLSCertThumbprint != "" {
		t.Fatalf("the pin %q outlived the registered set", updated.MTLSCertThumbprint)
	}
	if _, err := auth.AuthenticateClient(ctx, pinned, "legacy"); !errors.Is(err, ErrMTLSThumbprintMismatch) {
		t.Fatalf("the old pin after the set: err = %v, want ErrMTLSThumbprintMismatch", err)
	}
	if _, err := auth.AuthenticateClient(ctx, next, "legacy"); err != nil {
		t.Fatalf("the certificate of the set: %v", err)
	}
}

// TestUpdateApp_JWKSReplaced proves an update replaces the set as a whole: the
// old certificate stops at once, the address replaces the set and the set
// replaces the address.
func TestUpdateApp_JWKSReplaced(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	oldCert, newCert := validClientCert(t, "old"), validClientCert(t, "new")
	mgr, storage, app := registerSelfSigned(t, jwksOf(t, oldCert), "")
	auth := NewSelfSignedClientAuth(storage)

	uri := testJWKSURI
	updated, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKSURI: &uri})
	if err != nil {
		t.Fatalf("set the address: %v", err)
	}
	if updated.JWKS != "" || updated.JWKSURI != uri {
		t.Fatalf("jwks = %q, jwks_uri = %q, want the address alone", updated.JWKS, updated.JWKSURI)
	}

	jwks := jwksOf(t, newCert)
	updated, err = mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKS: &jwks})
	if err != nil {
		t.Fatalf("set the keys: %v", err)
	}
	if updated.JWKS != jwks || updated.JWKSURI != "" {
		t.Fatalf("jwks = %q, jwks_uri = %q, want the set alone", updated.JWKS, updated.JWKSURI)
	}
	if _, err := auth.AuthenticateClient(ctx, oldCert, app.ClientID); !errors.Is(err, ErrMTLSThumbprintMismatch) {
		t.Fatalf("replaced certificate: err = %v, want ErrMTLSThumbprintMismatch", err)
	}
	if _, err := auth.AuthenticateClient(ctx, newCert, app.ClientID); err != nil {
		t.Fatalf("new certificate: %v", err)
	}
}

// TestUpdateApp_JWKSRefused proves an update is held to the rules of
// registration and that a refused one leaves the stored set as it was.
func TestUpdateApp_JWKSRefused(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	cert := validClientCert(t, "client")
	jwks := jwksOf(t, cert)
	mgr, storage, app := registerSelfSigned(t, jwks, "")

	other, uri, plain, empty, bad := jwksOf(t, validClientCert(t, "other")), testJWKSURI, "http://client.example/jwks.json", "", "x"
	pin, basic := CertThumbprintS256(cert), AuthMethodClientSecretBasic
	cases := map[string]struct {
		opts UpdateAppOptions
		want error
	}{
		"both":                {UpdateAppOptions{JWKS: &other, JWKSURI: &uri}, ErrAppJWKSAndURI},
		"malformed set":       {UpdateAppOptions{JWKS: &bad}, ErrAppJWKSInvalid},
		"plain http":          {UpdateAppOptions{JWKSURI: &plain}, ErrAppJWKSURIInvalid},
		"last set removed":    {UpdateAppOptions{JWKS: &empty}, ErrMTLSThumbprintRequired},
		"pin beside a set":    {UpdateAppOptions{MTLSCertThumbprint: &pin}, ErrMTLSPinWithKeySet},
		"pin as the set goes": {UpdateAppOptions{JWKS: &empty, MTLSCertThumbprint: &pin}, ErrMTLSPinWithKeySet},
		"with another method": {UpdateAppOptions{JWKS: &other, TokenEndpointAuthMethod: &basic}, ErrAppFieldNotStored},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, tc.opts)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			assertInvalidInput(t, err)
		})
	}
	stored, err := storage.GetApp(ctx, app.ClientID)
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	if stored.JWKS != jwks || stored.TokenEndpointAuthMethod != AuthMethodSelfSignedTLSClientAuth {
		t.Fatalf("a refused update changed the record: jwks = %q, method = %q", stored.JWKS, stored.TokenEndpointAuthMethod)
	}
}

// TestUpdateApp_PinRefusedAsTheURIGoes: an update that clears a registered
// jwks_uri and sends a pin in the same call is refused; the address stays.
func TestUpdateApp_PinRefusedAsTheURIGoes(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	mgr, storage, app := registerSelfSigned(t, "", testJWKSURI)
	empty, pin := "", CertThumbprintS256(validClientCert(t, "client"))
	_, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKSURI: &empty, MTLSCertThumbprint: &pin})
	if !errors.Is(err, ErrMTLSPinWithKeySet) {
		t.Fatalf("err = %v, want ErrMTLSPinWithKeySet", err)
	}
	stored, err := storage.GetApp(ctx, app.ClientID)
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	if stored.JWKSURI != testJWKSURI || stored.MTLSCertThumbprint != "" {
		t.Fatalf("a refused update changed the record: jwks_uri = %q, pin = %q", stored.JWKSURI, stored.MTLSCertThumbprint)
	}
}

// TestUpdateApp_AnotherMethodDropsTheSet proves a client that leaves the
// method leaves its certificates too, so they do not return with the method.
func TestUpdateApp_AnotherMethodDropsTheSet(t *testing.T) {
	t.Parallel()
	mgr, _, app := registerSelfSigned(t, jwksOf(t, validClientCert(t, "client")), "")
	basic := AuthMethodClientSecretBasic
	updated, err := mgr.UpdateAppInTenant(grantorContext("app-admin"), "tenant-1", app.ClientID, UpdateAppOptions{TokenEndpointAuthMethod: &basic})
	if err != nil {
		t.Fatalf("UpdateAppInTenant: %v", err)
	}
	if updated.JWKS != "" || updated.JWKSURI != "" {
		t.Fatalf("jwks = %q, jwks_uri = %q, want neither", updated.JWKS, updated.JWKSURI)
	}
}

// recordingAuditLogger keeps the events written to it durably, through Log.
// An event given to LogAsync, which reports no failure, is kept apart: a
// certificate change must not be recorded that way. While fail is set, Log
// refuses every event, as a sink that is down.
// While failResolutions is set, Log refuses every record but an attempt.
type recordingAuditLogger struct {
	AuditLogger
	mu              sync.Mutex
	events          []*AuditEvent
	async           []*AuditEvent
	fail            error
	failResolutions bool
}

func (l *recordingAuditLogger) Log(_ context.Context, event *AuditEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return l.fail
	}
	if l.failResolutions && event.Outcome != AuditOutcomePending {
		return errors.New("audit sink refused the resolution")
	}
	l.events = append(l.events, event)
	return nil
}

func (l *recordingAuditLogger) LogAsync(event *AuditEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.async = append(l.async, event)
}

func (l *recordingAuditLogger) failWith(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail = err
}

func (l *recordingAuditLogger) take() []*AuditEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	events := l.events
	l.events = nil
	return events
}

// TestUpdateApp_JWKSChangeIsAudited proves that setting and changing either
// field is recorded with the actor, the client and the certificates it now
// has, and that an update which changes neither records nothing.
func TestUpdateApp_JWKSChangeIsAudited(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	log := &recordingAuditLogger{}
	mgr := NewAppManager(NewMemoryStorage(), nil, WithAppAuditLogger(log), withAppAdminGrants())
	oldCert, newCert := validClientCert(t, "old"), validClientCert(t, "new")

	requireEvent := func(action, clientID, field string, thumbprints []string) {
		t.Helper()
		e := requireResolvedCertificateRecords(t, log.take(), AuditOutcomeSuccess)
		if e.Action != action || e.TenantID != "tenant-1" ||
			e.Resource == nil || e.Resource.ID != clientID || e.Actor == nil || e.Actor.UserID != "alice" {
			t.Fatalf("event = %+v (actor %+v, resource %+v)", e, e.Actor, e.Resource)
		}
		if fields, _ := e.Details["changed"].([]string); len(fields) == 0 || fields[0] != field {
			t.Fatalf("changed = %v, want %s first", e.Details["changed"], field)
		}
		got, _ := e.Details["certificate_thumbprints"].([]string)
		if strings.Join(got, ",") != strings.Join(thumbprints, ",") {
			t.Fatalf("certificate_thumbprints = %v, want %v", got, thumbprints)
		}
	}

	app, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, oldCert), ""))
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	requireEvent(auditActionClientCertificatesSet, app.ClientID, "jwks", []string{CertThumbprintS256(oldCert)})

	jwks := jwksOf(t, newCert)
	if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKS: &jwks}); err != nil {
		t.Fatalf("UpdateAppInTenant(jwks): %v", err)
	}
	requireEvent(auditActionClientCertificatesChanged, app.ClientID, "jwks", []string{CertThumbprintS256(newCert)})

	name := "renamed"
	if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{Name: &name, JWKS: &jwks}); err != nil {
		t.Fatalf("UpdateAppInTenant(name): %v", err)
	}
	if events := log.take(); len(events) != 0 {
		t.Fatalf("an update that left the certificates recorded %d events", len(events))
	}

	uri := testJWKSURI
	if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKSURI: &uri}); err != nil {
		t.Fatalf("UpdateAppInTenant(jwks_uri): %v", err)
	}
	requireEvent(auditActionClientCertificatesChanged, app.ClientID, "jwks", nil)
}

// TestRegisterApp_AuditSinkFailureRefusesRegistration: a client whose
// certificates cannot be recorded is not registered, and a retry after the
// sink recovers records the event and registers it.
func TestRegisterApp_AuditSinkFailureRefusesRegistration(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	log := &recordingAuditLogger{}
	mgr := NewAppManager(NewMemoryStorage(), nil, WithAppAuditLogger(log))
	cert := validClientCert(t, "svc")

	sinkDown := errors.New("audit sink down")
	log.failWith(sinkDown)
	if _, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, cert), "")); !errors.Is(err, sinkDown) {
		t.Fatalf("RegisterApp with the sink down: err = %v, want the sink failure", err)
	}
	requireNoApps(t, mgr)

	log.failWith(nil)
	app, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, cert), ""))
	if err != nil {
		t.Fatalf("RegisterApp after the sink recovered: %v", err)
	}
	events := log.take()
	if pending := requireResolvedCertificateRecords(t, events, AuditOutcomeSuccess); pending.Action != auditActionClientCertificatesSet || pending.Resource.ID != app.ClientID {
		t.Fatalf("the retried registration recorded %+v, want its attempt", pending)
	}
}

// TestUpdateApp_AuditSinkFailureRefusesRotation: a rotation whose event cannot
// be recorded leaves the old certificates in place, and a retry after the sink
// recovers records the event and rotates.
func TestUpdateApp_AuditSinkFailureRefusesRotation(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	log := &recordingAuditLogger{}
	storage := NewMemoryStorage()
	mgr := NewAppManager(storage, nil, WithAppAuditLogger(log), withAppAdminGrants())
	oldCert, newCert := validClientCert(t, "old"), validClientCert(t, "new")
	app, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, oldCert), ""))
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	log.take()

	sinkDown := errors.New("audit sink down")
	log.failWith(sinkDown)
	jwks := jwksOf(t, newCert)
	if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKS: &jwks}); !errors.Is(err, sinkDown) {
		t.Fatalf("rotation with the sink down: err = %v, want the sink failure", err)
	}
	stored, err := storage.GetApp(ctx, app.ClientID)
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	if stored.JWKS == jwks {
		t.Fatal("a rotation whose event was not recorded was written")
	}

	log.failWith(nil)
	if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKS: &jwks}); err != nil {
		t.Fatalf("rotation after the sink recovered: %v", err)
	}
	if pending := requireResolvedCertificateRecords(t, log.take(), AuditOutcomeSuccess); pending.Action != auditActionClientCertificatesChanged {
		t.Fatalf("the retried rotation recorded %+v, want its attempt", pending)
	}
	if n := len(log.async); n != 0 {
		t.Fatalf("%d certificate events went to LogAsync", n)
	}
}

// TestRegisterApp_AuditOmitsJWKSURIQuery: the certificate event names the
// address of a jwks_uri without its query, which may carry a credential, and
// a digest of the whole address.
func TestRegisterApp_AuditOmitsJWKSURIQuery(t *testing.T) {
	t.Parallel()
	log := &recordingAuditLogger{}
	mgr := NewAppManager(NewMemoryStorage(), nil, WithAppAuditLogger(log))
	const secret = "not-a-real-value"
	uri := "https://client.example/keys/jwks.json?X-Amz-Signature=" + secret + "&token=" + secret
	if _, err := mgr.RegisterApp(context.Background(), "tenant-1", selfSignedOptions("", uri)); err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	events := log.take()
	requireResolvedCertificateRecords(t, events, AuditOutcomeSuccess)
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("the event carries the query of the jwks_uri: %s", raw)
	}
	if got := events[0].Details["jwks_uri"]; got != "https://client.example/keys/jwks.json" {
		t.Fatalf("jwks_uri = %v, want the address without its query", got)
	}
	if fields, _ := events[0].Details["changed"].([]string); len(fields) != 1 || fields[0] != "jwks_uri" {
		t.Fatalf("changed = %v, want [jwks_uri]", events[0].Details["changed"])
	}
	if digest, _ := events[0].Details["jwks_uri_sha256"].(string); len(digest) != 64 {
		t.Fatalf("jwks_uri_sha256 = %q, want a hex SHA-256 digest", digest)
	}
}
