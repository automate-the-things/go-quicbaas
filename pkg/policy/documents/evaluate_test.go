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

package documents

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	admissionpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/admission"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/kinds"
)

// TestEvaluate_AdmissionGateDecidesFromSignedDocument proves the intake gate
// decides from the project's signed admission document in the store: no
// document admits an open project, a closed-intake document refuses it.
func TestEvaluate_AdmissionGateDecidesFromSignedDocument(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, &fakeKeys{})
	gate := admissionpolicy.Gate{Docs: svc}
	project := &orchestration.Project{ID: "proj-1", TenantID: "acme"}
	task := &orchestration.Task{ID: "task-1", TenantID: "acme", ProjectID: "proj-1"}

	if err := gate.AdmitIntake(ctx, "acme", "proj-1", project, nil, task); err != nil {
		t.Fatalf("no document: %v, want the Go default to admit", err)
	}

	closed := policy.Document{Kind: policy.KindIntake, Name: "proj-1", Version: 1, Spec: json.RawMessage(`{"intake":"closed"}`)}
	if _, err := svc.Put(ctx, "acme", closed); err != nil {
		t.Fatalf("put: %v", err)
	}
	err := gate.AdmitIntake(ctx, "acme", "proj-1", project, nil, task)
	var refused *admissionpolicy.RefusedError
	if !errors.As(err, &refused) || !errors.Is(err, orchestration.ErrProjectParked) {
		t.Fatalf("closed intake: %v, want a RefusedError that is ErrProjectParked", err)
	}

	decision, err := svc.Evaluate(ctx, "acme", policy.KindIntake, "other", admissionpolicy.Request{TenantID: "acme", ProjectID: "other"})
	if !errors.Is(err, policy.ErrNotFound) || decision.Allow {
		t.Errorf("absent document: %+v, %v, want ErrNotFound", decision, err)
	}
}

// TestEvaluate_LegacyAdmissionDocumentKeepsDeciding: a project's intake
// document signed under the admission kind, before intake had its own, still
// reads back verified and decides as it did, closed or open; an intake
// document, once put, takes precedence.
func TestEvaluate_LegacyAdmissionDocumentKeepsDeciding(t *testing.T) {
	ctx := context.Background()
	resolver := &memResolver{stores: map[string]qrdbsdk.KVStore{}}
	e, err := kinds.New(testKeys)
	if err != nil {
		t.Fatal(err)
	}
	st, err := policy.NewStore(resolver, e)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(st, testKeys, &fakeKeys{})
	if err != nil {
		t.Fatal(err)
	}
	// A legacy document is one stored before intake had its own kind: it is
	// written straight to the store, since a put under admission is refused.
	storeLegacy := func(d policy.Document) {
		t.Helper()
		d.Tenant = "acme"
		sd, err := policy.Sign(ctx, testKeys, d)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(sd)
		if err != nil {
			t.Fatal(err)
		}
		kv, err := resolver.Resolve(ctx, "acme")
		if err != nil {
			t.Fatal(err)
		}
		if err := kv.Put(ctx, "policy/admission/"+d.Name, raw); err != nil {
			t.Fatal(err)
		}
	}
	gate := admissionpolicy.Gate{Docs: svc}
	project := &orchestration.Project{ID: "proj-1", TenantID: "acme"}
	task := &orchestration.Task{ID: "task-1", TenantID: "acme", ProjectID: "proj-1"}

	legacy := policy.Document{Kind: policy.KindAdmission, Name: "proj-1", Version: 1, Spec: json.RawMessage(`{"intake":"closed"}`)}
	// A new intake-shaped admission write is refused (#3776).
	if _, err := svc.Put(ctx, "acme", legacy); !errors.Is(err, policy.ErrReadOnlyKind) {
		t.Fatalf("put of a new admission intake document: err = %v, want ErrReadOnlyKind", err)
	}
	storeLegacy(legacy)
	if got, err := svc.Get(ctx, "acme", policy.KindAdmission, "proj-1"); err != nil || string(got.Spec) != `{"intake":"closed"}` {
		t.Fatalf("get legacy = %+v, %v", got, err)
	}
	err = gate.AdmitIntake(ctx, "acme", "proj-1", project, nil, task)
	var refused *admissionpolicy.RefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("closed legacy document: %v, want a RefusedError", err)
	}

	open := policy.Document{Kind: policy.KindIntake, Name: "proj-1", Version: 1, Spec: json.RawMessage(`{"intake":"open"}`)}
	if _, err := svc.Put(ctx, "acme", open); err != nil {
		t.Fatalf("put intake: %v", err)
	}
	if err := gate.AdmitIntake(ctx, "acme", "proj-1", project, nil, task); err != nil {
		t.Fatalf("open intake document over a closed legacy one: %v, want admitted", err)
	}

	openLegacy := policy.Document{Kind: policy.KindAdmission, Name: "proj-2", Version: 1, Spec: json.RawMessage(`{"intake":"open"}`)}
	storeLegacy(openLegacy)
	p2 := &orchestration.Project{ID: "proj-2", TenantID: "acme"}
	if err := gate.AdmitIntake(ctx, "acme", "proj-2", p2, nil, task); err != nil {
		t.Fatalf("open legacy document: %v, want admitted", err)
	}
}

// TestService_WorkloadNetworkRoundTrip: the documents service signs, stores,
// verifies and serves a workload-network document, and refuses an invalid one.
func TestService_WorkloadNetworkRoundTrip(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, &fakeKeys{})
	spec := `{"selector":{"matchLabels":{"app":"api"}},"ingress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":8443}]}]}`
	doc := policy.Document{Kind: policy.KindWorkloadNetwork, Name: "api", Version: 1, Spec: json.RawMessage(spec)}
	if _, err := svc.Put(ctx, "acme", doc); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := svc.Get(ctx, "acme", policy.KindWorkloadNetwork, "api")
	if err != nil || string(got.Spec) != spec || got.Version != 1 {
		t.Fatalf("get = %+v, %v", got, err)
	}
	bad := policy.Document{Kind: policy.KindWorkloadNetwork, Name: "bad", Version: 1, Spec: json.RawMessage(`{"ingress":[]}`)}
	if _, err := svc.Put(ctx, "acme", bad); !errors.Is(err, policy.ErrInvalidSpec) {
		t.Fatalf("put without a selector = %v, want ErrInvalidSpec", err)
	}
}
