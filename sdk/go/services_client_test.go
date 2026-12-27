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

package quicbaas

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
)

// TestClient_Compute_Services calls the service plane as the package
// example does, sdk.Compute().Services(), through the client New returns.
func TestClient_Compute_Services(t *testing.T) {
	var gotService, gotMethod string
	mt := &mockTransport{requestFn: func(_ context.Context, service, method string, req interface{}) (interface{}, error) {
		gotService, gotMethod = service, method
		nr, ok := req.(*services.NameRequest)
		if !ok {
			t.Fatalf("request = %T, want *services.NameRequest", req)
		}
		return &services.Record{Name: nr.Name}, nil
	}}
	var sdk Client = &client{transport: mt, opts: defaultOptions()}
	compute, ok := sdk.(ComputeProvider)
	if !ok {
		t.Fatal("the client does not implement ComputeProvider")
	}
	rec, err := compute.Compute().Services().Start(context.Background(), "web")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if rec.Name != "web" || gotService != services.ServiceName || gotMethod != "Start" {
		t.Fatalf("record %q via %s.%s, want web via %s.Start", rec.Name, gotService, gotMethod, services.ServiceName)
	}
	if compute.Compute().Services() != sdk.Services() {
		t.Error("Compute().Services() should be the client's services client")
	}
}

func TestClient_Services_NonNil_AndCached(t *testing.T) {
	c := &client{transport: &mockTransport{}, opts: defaultOptions()}
	first := c.Services()
	if first == nil {
		t.Fatal("Services() returned nil")
	}
	if second := c.Services(); first != second {
		t.Error("Services() should return the same instance across calls")
	}
	if got := (&clusterManagementService{c: c}).Services(); got != first {
		t.Error("the cluster management group should delegate Services() to the client")
	}
}
