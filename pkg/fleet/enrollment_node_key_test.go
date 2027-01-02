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

package fleet

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/agentcert"
)

// stampNodeKey records the key of cfg's node certificate on creds, as an
// enrolment with that certificate does.
func stampNodeKey(t *testing.T, cfg *Config, creds *persistedCredentials) {
	t.Helper()
	key, err := nodeKeyThumbprint(cfg)
	if err != nil {
		t.Fatalf("node key thumbprint: %v", err)
	}
	if key == "" {
		t.Fatal("node key thumbprint is empty; the config names no node certificate")
	}
	creds.NodeKeySPKI = key
}

// Cached credentials are reused while the node certificate carries the key
// they were enrolled with; a node given a new key enrols again and records
// the new key.
func TestProductionEnroller_NewNodeKeyEnrolsAgain(t *testing.T) {
	t.Parallel()
	stub := &serverStub{
		t: t,
		registerBody: mustJSON(t, map[string]any{
			"client_id":          "client-new",
			"client_secret":      "secret-new",
			"agent_id":           "agent-new",
			"service_account_id": "sa-new",
			"role":               "agent-runtime",
			"scopes":             []string{orchestration.AgentScopeRuntimeSpawn},
		}),
		tokenBody: mustJSON(t, map[string]any{
			"access_token": "jwt",
			"token_type":   "Bearer",
			"expires_in":   300,
		}),
	}
	srv := httptest.NewTLSServer(stub.handler())
	defer srv.Close()

	cfg := newEnrollerConfig(t, srv.URL)
	if err := os.MkdirAll(cfg.WorkDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cached := &persistedCredentials{
		ClientID:         "client-cached",
		ClientSecret:     "secret-cached",
		AgentID:          "agent-cached",
		ServiceAccountID: "sa-cached",
		Role:             "agent-runtime",
		Scopes:           []string{orchestration.AgentScopeRuntimeSpawn},
	}
	stampNodeKey(t, cfg, cached)
	if err := writeCredentials(context.Background(), credentialsPath(cfg), cached); err != nil {
		t.Fatalf("seed creds: %v", err)
	}
	enroller := newProdEnroller(t, srv.Client())

	if _, err := enroller.Enroll(context.Background(), cfg); err != nil {
		t.Fatalf("Enroll with the enrolled key: %v", err)
	}
	if got := stub.registerHits.Load(); got != 0 {
		t.Fatalf("enroll endpoint hit %d times while the node key was unchanged; want 0", got)
	}

	// The node is given a new certificate and key.
	cfg.NodeCertFile, cfg.NodeKeyFile, _ = agentcert.Write(t, t.TempDir())
	newKey, err := nodeKeyThumbprint(cfg)
	if err != nil {
		t.Fatalf("new node key thumbprint: %v", err)
	}
	if newKey == cached.NodeKeySPKI {
		t.Fatal("the new node certificate carries the old key")
	}

	identity, err := enroller.Enroll(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Enroll with a new key: %v", err)
	}
	if got := stub.registerHits.Load(); got != 1 {
		t.Fatalf("enroll endpoint hit %d times after the node key changed; want 1", got)
	}
	if identity.ClientID != "client-new" {
		t.Errorf("identity client = %q, want the freshly enrolled client-new", identity.ClientID)
	}
	stored, ok, err := readCredentials(context.Background(), credentialsPath(cfg))
	if err != nil || !ok {
		t.Fatalf("read stored credentials: ok=%v err=%v", ok, err)
	}
	if stored.NodeKeySPKI != newKey {
		t.Errorf("stored node key = %q, want the new key %q", stored.NodeKeySPKI, newKey)
	}
	if stored.ClientID != "client-new" {
		t.Errorf("stored client = %q, want client-new", stored.ClientID)
	}
}

// A credentials file written before node keys were bound (an existing
// installation's, with no node_key_spki field at all) is not reused: remote
// dispatch requires the registered key, so the node enrols again and the
// key its enrolment proved is persisted with the new credentials.
func TestProductionEnroller_PreKeyBindingCredentialsEnrolAndPersistTheKey(t *testing.T) {
	t.Parallel()
	stub := &serverStub{
		t: t,
		registerBody: mustJSON(t, map[string]any{
			"client_id":          "client-upgraded",
			"client_secret":      "secret-upgraded",
			"agent_id":           "agent-upgraded",
			"service_account_id": "sa-upgraded",
			"role":               "agent-runtime",
			"scopes":             []string{orchestration.AgentScopeRuntimeSpawn},
		}),
		tokenBody: mustJSON(t, map[string]any{
			"access_token": "jwt",
			"token_type":   "Bearer",
			"expires_in":   300,
		}),
	}
	srv := httptest.NewTLSServer(stub.handler())
	defer srv.Close()

	cfg := newEnrollerConfig(t, srv.URL)
	// Credentials with no bound key, as a release before node key binding had.
	if err := writeCredentials(context.Background(), credentialsPath(cfg), &persistedCredentials{
		ClientID: "client-legacy", ClientSecret: "secret-legacy",
		AgentID: "agent-legacy", ServiceAccountID: "sa-legacy", Role: "agent-runtime",
		Scopes: []string{orchestration.AgentScopeRuntimeSpawn},
	}); err != nil {
		t.Fatalf("seed legacy creds: %v", err)
	}
	seeded, ok, err := readCredentials(context.Background(), credentialsPath(cfg))
	if err != nil || !ok || seeded.NodeKeySPKI != "" || seeded.ClientID != "client-legacy" {
		t.Fatalf("the seeded record must read as unbound legacy credentials: %+v ok=%v err=%v", seeded, ok, err)
	}
	wantKey, err := nodeKeyThumbprint(cfg)
	if err != nil || wantKey == "" {
		t.Fatalf("node key thumbprint: %q %v", wantKey, err)
	}

	identity, err := newProdEnroller(t, srv.Client()).Enroll(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Enroll over legacy credentials: %v", err)
	}
	if got := stub.registerHits.Load(); got != 1 {
		t.Fatalf("enroll endpoint hit %d times over credentials with no bound key; want 1", got)
	}
	if identity.ClientID != "client-upgraded" {
		t.Errorf("identity client = %q, want the re-enrolled client-upgraded", identity.ClientID)
	}
	stored, ok, err := readCredentials(context.Background(), credentialsPath(cfg))
	if err != nil || !ok {
		t.Fatalf("read stored credentials: ok=%v err=%v", ok, err)
	}
	if stored.NodeKeySPKI != wantKey {
		t.Errorf("stored node key = %q, want the enrolled key %q", stored.NodeKeySPKI, wantKey)
	}
	if stored.ClientID != "client-upgraded" {
		t.Errorf("stored client = %q, want client-upgraded", stored.ClientID)
	}
}

// The key stored with the credentials is the key of the certificate the
// enrolment handshake presented, not the key the node certificate file
// holds when the two differ.
func TestProductionEnroller_StoresTheKeyTheEnrolmentProved(t *testing.T) {
	t.Parallel()
	stub := &serverStub{
		t: t,
		registerBody: mustJSON(t, map[string]any{
			"client_id":          "client-a",
			"client_secret":      "secret-a",
			"agent_id":           "agent-a",
			"service_account_id": "sa-a",
			"role":               "agent-runtime",
			"scopes":             []string{orchestration.AgentScopeRuntimeSpawn},
		}),
		tokenBody: mustJSON(t, map[string]any{
			"access_token": "jwt",
			"token_type":   "Bearer",
			"expires_in":   300,
		}),
	}
	var seen atomic.Pointer[x509.Certificate]
	srv := httptest.NewUnstartedServer(stub.handler())
	srv.TLS = &tls.Config{
		ClientAuth: tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) > 0 {
				if c, err := x509.ParseCertificate(raw[0]); err == nil {
					seen.Store(c)
				}
			}
			return nil
		},
	}
	srv.StartTLS()
	defer srv.Close()

	// Key A is the one the client presents; the config's files hold key B.
	certA, keyA, _ := agentcert.Write(t, t.TempDir())
	pairA, err := tls.LoadX509KeyPair(certA, keyA)
	if err != nil {
		t.Fatalf("load key A: %v", err)
	}
	client := srv.Client()
	client.Transport.(*http.Transport).TLSClientConfig.Certificates = []tls.Certificate{pairA}
	leafA, err := x509.ParseCertificate(pairA.Certificate[0])
	if err != nil {
		t.Fatalf("parse key A certificate: %v", err)
	}
	wantA := qrdbsdk.ComputeSPKIThumbprint(leafA)

	cfg := newEnrollerConfig(t, srv.URL)
	if err := os.MkdirAll(cfg.WorkDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	keyB, err := nodeKeyThumbprint(cfg)
	if err != nil {
		t.Fatalf("key B thumbprint: %v", err)
	}
	if keyB == wantA {
		t.Fatal("keys A and B are the same key")
	}

	enroller := newProdEnroller(t, client)
	if _, err := enroller.ReregisterWithConfig(context.Background(), cfg); err != nil {
		t.Fatalf("ReregisterWithConfig: %v", err)
	}
	if got := seen.Load(); got == nil || qrdbsdk.ComputeSPKIThumbprint(got) != wantA {
		t.Fatal("the server did not receive key A's certificate")
	}
	stored, ok, err := readCredentials(context.Background(), credentialsPath(cfg))
	if err != nil || !ok {
		t.Fatalf("read stored credentials: ok=%v err=%v", ok, err)
	}
	if stored.NodeKeySPKI != wantA {
		t.Errorf("stored node key = %q, want key A %q (key B is %q)", stored.NodeKeySPKI, wantA, keyB)
	}
}
