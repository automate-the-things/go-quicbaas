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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
)

// servicesRoute records one request the services server received.
type servicesRoute struct{ method, path, body string }

// servicesServer answers each request with a record named after the path,
// in the JSON shape quicbaasd's handlers write, and records the requests.
func servicesServer(t *testing.T) (*httptest.Server, func() []servicesRoute) {
	t.Helper()
	var mu sync.Mutex
	var got []servicesRoute
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, servicesRoute{r.Method, r.URL.EscapedPath(), string(body)})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/v1/services/missing/start":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found","code":"NOT_FOUND"}`)
		default:
			if r.Method == http.MethodPost && r.URL.Path == "/api/v1/services" {
				w.WriteHeader(http.StatusCreated)
			}
			_, _ = io.WriteString(w, `{"tenant":"acme","name":"web","state":"running","revision":2,"restarts":1,`+
				`"grants":{"name":"name:acme/web"},"updated_at":"2026-11-14T00:00:00Z","key_id":"k",`+
				`"manifest":{"name":"web","tenant":"acme"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []servicesRoute {
		mu.Lock()
		defer mu.Unlock()
		return append([]servicesRoute(nil), got...)
	}
}

func TestRESTServices_RoutesAndRecords(t *testing.T) {
	srv, routes := servicesServer(t)
	client := servicesclient.NewClient(newTestTransport(t, srv))
	ctx := context.Background()
	signed := &servicesclient.SignedManifest{Payload: []byte(`{"name":"web"}`), KeyID: "k", Signature: []byte{1, 2}}

	rec, err := client.Deploy(ctx, signed)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != "running" || rec.Revision != 2 || rec.Grants["name"] != "name:acme/web" || rec.UpdatedAt.IsZero() {
		t.Fatalf("record = %+v", rec)
	}
	var m struct{ Name string }
	if err := json.Unmarshal(rec.Manifest, &m); err != nil || m.Name != "web" {
		t.Fatalf("manifest %s, %v", rec.Manifest, err)
	}
	release := &servicesclient.SignedRelease{Payload: []byte(`{"name":"web","revision":2}`), KeyID: "k", Signature: []byte{3, 4}}
	if _, err := client.Redeploy(ctx, release); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []func(context.Context, string) (*servicesclient.Record, error){
		client.Start, client.Stop, client.Resume, client.Restart,
	} {
		if _, err := verb(ctx, "web"); err != nil {
			t.Fatal(err)
		}
	}
	if err := client.Undeploy(ctx, "web"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Start(ctx, "missing"); err == nil {
		t.Fatal("a 404 start succeeded")
	}

	want := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/services"}, {http.MethodPut, "/api/v1/services"},
		{http.MethodPost, "/api/v1/services/web/start"}, {http.MethodPost, "/api/v1/services/web/stop"},
		{http.MethodPost, "/api/v1/services/web/resume"}, {http.MethodPost, "/api/v1/services/web/restart"},
		{http.MethodDelete, "/api/v1/services/web"}, {http.MethodPost, "/api/v1/services/missing/start"},
	}
	got := routes()
	if len(got) != len(want) {
		t.Fatalf("got %d requests, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].method != w.method || got[i].path != w.path {
			t.Fatalf("request %d = %s %s, want %s %s", i, got[i].method, got[i].path, w.method, w.path)
		}
	}
	var body struct{ Manifest servicesclient.SignedManifest }
	if err := json.Unmarshal([]byte(got[0].body), &body); err != nil || body.Manifest.KeyID != "k" || string(body.Manifest.Payload) != `{"name":"web"}` {
		t.Fatalf("deploy body %s, %v", got[0].body, err)
	}
	var redeploy struct{ Release servicesclient.SignedRelease }
	if err := json.Unmarshal([]byte(got[1].body), &redeploy); err != nil || redeploy.Release.KeyID != "k" ||
		string(redeploy.Release.Payload) != `{"name":"web","revision":2}` {
		t.Fatalf("redeploy body %s, %v", got[1].body, err)
	}
}

func TestRESTServices_RefusesUnknownMethodsAndWrongTypes(t *testing.T) {
	srv, _ := servicesServer(t)
	tr := newTestTransport(t, srv)
	if _, err := tr.handleServicesRequest(context.Background(), "Watch", nil); err == nil {
		t.Fatal("an unknown method was served")
	}
	if _, err := tr.handleServicesRequest(context.Background(), "Deploy", &servicesclient.NameRequest{}); err == nil {
		t.Fatal("a name request deployed")
	}
	if _, err := tr.handleServicesRequest(context.Background(), "Start", &servicesclient.DeployRequest{}); err == nil {
		t.Fatal("a deploy request started")
	}
	if _, err := tr.handleServicesRequest(context.Background(), "Redeploy", &servicesclient.DeployRequest{}); err == nil {
		t.Fatal("a deploy request redeployed")
	}
	if _, err := tr.handleServicesRequest(context.Background(), "Redeploy", &servicesclient.RedeployRequest{}); err == nil {
		t.Fatal("a redeploy without a release was sent")
	}
}

func TestServicesHandler_DeployKeepsProbes(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	// The server verifies the posted manifest with the runtime's keyring and
	// answers a record that carries the manifest as verified.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req servicesclient.DeployRequest
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/services" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Manifest == nil {
			http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
			return
		}
		verified, err := rt.Verifier.Verify(&serviceplane.SignedManifest{Payload: req.Manifest.Payload, KeyID: req.Manifest.KeyID, Signature: req.Manifest.Signature})
		if err != nil {
			http.Error(w, `{"error":"refused"}`, http.StatusBadRequest)
			return
		}
		raw, err := json.Marshal(verified)
		if err != nil {
			http.Error(w, `{"error":"encode"}`, http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tenant": verified.Tenant, "name": verified.Name, "state": "running", "revision": 1,
			"key_id": req.Manifest.KeyID, "manifest": json.RawMessage(raw),
		})
	}))
	t.Cleanup(srv.Close)
	client := servicesclient.NewClient(newTestTransport(t, srv))
	n := func(v int) *int { return &v }
	m := serviceplanetest.Manifest("acme", "web")
	m.Ports = []serviceplane.Port{{Name: "http", Port: 8080, Protocol: "tcp"}}
	m.Containers[0].LivenessProbe = &serviceplane.Probe{
		HTTPGet:       &serviceplane.HTTPGetProbe{Path: "/healthz", Port: "http"},
		PeriodSeconds: n(7), TimeoutSeconds: n(2), FailureThreshold: n(4), SuccessThreshold: n(1), InitialDelaySeconds: n(3),
	}
	m.Containers[0].ReadinessProbe = &serviceplane.Probe{
		Exec:          &serviceplane.ExecProbe{Command: []string{"/bin/ready", "--quick"}},
		PeriodSeconds: n(5), TimeoutSeconds: n(1), FailureThreshold: n(2), SuccessThreshold: n(2), InitialDelaySeconds: n(0),
	}
	m.Containers[0].StartupProbe = &serviceplane.Probe{
		TCPSocket:     &serviceplane.TCPSocketProbe{Port: "http"},
		PeriodSeconds: n(1), TimeoutSeconds: n(3), FailureThreshold: n(30), SuccessThreshold: n(1), InitialDelaySeconds: n(4),
	}
	m.RestartPolicy = serviceplane.RestartOnFailure
	sm, err := serviceplane.Sign(m, serviceplanetest.KeyID, rt.Key)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := client.Deploy(context.Background(), &servicesclient.SignedManifest{Payload: sm.Payload, KeyID: sm.KeyID, Signature: sm.Signature})
	if err != nil {
		t.Fatal(err)
	}
	var got serviceplane.Manifest
	if err := json.Unmarshal(rec.Manifest, &got); err != nil {
		t.Fatalf("manifest %s: %v", rec.Manifest, err)
	}
	if !reflect.DeepEqual(got.Containers, m.Containers) || got.RestartPolicy != m.RestartPolicy {
		t.Fatalf("deployed containers = %+v, policy %q; want %+v, %q", got.Containers, got.RestartPolicy, m.Containers, m.RestartPolicy)
	}
}
