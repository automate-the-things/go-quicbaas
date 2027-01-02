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

package services

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

func TestServicesJob_ClientNamesItsMethodsAndRequests(t *testing.T) {
	ctx := context.Background()
	job := &SignedJob{Payload: []byte("p"), KeyID: "k", Signature: []byte("s")}
	ft := &fakeTransport{reply: &JobRecord{Name: "report"}}
	c := NewClient(ft)
	if rec, err := c.DeployJob(ctx, job); err != nil || rec.Name != "report" {
		t.Fatalf("deploy job = %+v, %v", rec, err)
	}
	if rec, err := c.GetJob(ctx, "report"); err != nil || rec.Name != "report" {
		t.Fatalf("get job = %+v, %v", rec, err)
	}
	ft.reply = nil
	if err := c.UndeployJob(ctx, "report"); err != nil {
		t.Fatal(err)
	}
	ft.reply = []*JobRecord{{Name: "report"}}
	if recs, err := c.ListJobs(ctx); err != nil || len(recs) != 1 || recs[0].Name != "report" {
		t.Fatalf("list jobs = %+v, %v", recs, err)
	}
	for i, m := range []string{"DeployJob", "GetJob", "UndeployJob", "ListJobs"} {
		if ft.calls[i] != ServiceName+"/"+m {
			t.Fatalf("call %d = %s, want %s", i, ft.calls[i], m)
		}
	}
	if r := ft.reqs[0].(*DeployJobRequest); r.Job != job {
		t.Fatalf("deploy job request = %+v", r)
	}
	for _, i := range []int{1, 2} {
		if r := ft.reqs[i].(*NameRequest); r.Name != "report" {
			t.Fatalf("request %d = %+v", i, r)
		}
	}
}

func TestServicesJob_ClientRefusesBeforeTheWireAndChecksReplies(t *testing.T) {
	ctx := context.Background()
	ft := &fakeTransport{}
	c := NewClient(ft)
	for _, bad := range []*SignedJob{nil, {KeyID: "k", Signature: []byte("s")}, {Payload: []byte("p"), Signature: []byte("s")}, {Payload: []byte("p"), KeyID: "k"}} {
		if _, err := c.DeployJob(ctx, bad); !errors.IsInvalidInput(err) {
			t.Fatalf("deploy job %+v = %v", bad, err)
		}
	}
	if _, err := c.GetJob(ctx, ""); !errors.IsInvalidInput(err) {
		t.Fatalf("get job without a name = %v", err)
	}
	if err := c.UndeployJob(ctx, ""); !errors.IsInvalidInput(err) {
		t.Fatalf("undeploy job without a name = %v", err)
	}
	if len(ft.calls) != 0 {
		t.Fatalf("refused calls reached the transport: %v", ft.calls)
	}
	ft.reply = &Record{}
	if _, err := c.GetJob(ctx, "report"); errors.Code(err) != errors.CodeInternal {
		t.Fatalf("wrong get reply = %v", err)
	}
	if _, err := c.ListJobs(ctx); errors.Code(err) != errors.CodeInternal {
		t.Fatalf("wrong list reply = %v", err)
	}
	ft.err = errors.NewNotFound("x", "gone")
	if err := c.UndeployJob(ctx, "report"); !errors.IsNotFound(err) {
		t.Fatalf("transport error = %v", err)
	}
}
