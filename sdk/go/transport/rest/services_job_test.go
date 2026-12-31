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
	"testing"

	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

func TestServicesJob_RoutesAndRecords(t *testing.T) {
	const record = `{"tenant":"acme","name":"report","generation":"g1","runs":4,"grants":{"rbac":"rbac:acme/report"},` +
		`"scheduler_job":9007199254740993,"created_at":"2026-12-27T00:00:00Z","updated_at":"2026-12-28T00:00:00Z",` +
		`"key_id":"k","manifest":{"name":"report"}}`
	var got []string
	var body servicesclient.DeployJobRequest
	mux := http.NewServeMux()
	serve := func(pattern string, code int, reply string) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			got = append(got, r.Method+" "+r.URL.EscapedPath())
			if r.Method == http.MethodPost {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("deploy body: %v", err)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = io.WriteString(w, reply)
		})
	}
	serve("POST /api/v1/services/jobs", http.StatusCreated, record)
	serve("GET /api/v1/services/jobs", http.StatusOK, "["+record+"]")
	serve("GET /api/v1/services/jobs/report", http.StatusOK, record)
	serve("GET /api/v1/services/jobs/missing", http.StatusNotFound, `{"error":"not found","code":"NOT_FOUND"}`)
	serve("DELETE /api/v1/services/jobs/report", http.StatusNoContent, "")
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	tr := newTestTransport(t, srv)
	client := servicesclient.NewClient(tr)
	ctx := context.Background()

	check := func(rec *servicesclient.JobRecord, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if rec.Tenant != "acme" || rec.Name != "report" || rec.Generation != "g1" || rec.Runs != 4 || rec.SchedulerJob != 9007199254740993 ||
			rec.Grants["rbac"] != "rbac:acme/report" || rec.CreatedAt.IsZero() || rec.UpdatedAt.IsZero() ||
			rec.KeyID != "k" || string(rec.Manifest) != `{"name":"report"}` {
			t.Fatalf("record = %+v", rec)
		}
	}
	check(client.DeployJob(ctx, &servicesclient.SignedJob{Payload: []byte(`{"name":"report"}`), KeyID: "k", Signature: []byte{1, 2}}))
	if body.Job == nil || string(body.Job.Payload) != `{"name":"report"}` || body.Job.KeyID != "k" || len(body.Job.Signature) != 2 {
		t.Fatalf("deploy body = %+v", body.Job)
	}
	check(client.GetJob(ctx, "report"))
	recs, err := client.ListJobs(ctx)
	if err != nil || len(recs) != 1 {
		t.Fatalf("list = %+v, %v", recs, err)
	}
	check(recs[0], nil)
	if _, err := client.GetJob(ctx, "missing"); !sdkerrors.IsNotFound(err) {
		t.Fatalf("get of a missing job = %v", err)
	}
	if err := client.UndeployJob(ctx, "report"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"POST /api/v1/services/jobs", "GET /api/v1/services/jobs/report", "GET /api/v1/services/jobs",
		"GET /api/v1/services/jobs/missing", "DELETE /api/v1/services/jobs/report",
	}
	if len(got) != len(want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("requests = %v, want %v", got, want)
		}
	}
	for _, method := range []string{"DeployJob", "UndeployJob", "GetJob"} {
		if _, err := tr.handleServicesRequest(ctx, method, "wrong"); !sdkerrors.IsInvalidInput(err) {
			t.Fatalf("%s of a string = %v", method, err)
		}
	}
	if _, err := tr.handleServicesRequest(ctx, "DeployJob", &servicesclient.DeployJobRequest{}); !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("deploy with no job = %v", err)
	}
}
