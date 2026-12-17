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
	"net/http/httptest"
	"os"
	"testing"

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
	if err := writeCredentials(credentialsPath(cfg), cached); err != nil {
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
	stored, ok, err := readCredentials(credentialsPath(cfg))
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
