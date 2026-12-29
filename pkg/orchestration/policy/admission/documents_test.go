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

package admission_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/admission"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/agentkinds"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
)

// oneStore resolves every tenant to the same store: these tests use one tenant.
type oneStore struct{ kv qrdbsdk.KVStore }

func (r oneStore) Resolve(context.Context, string) (qrdbsdk.KVStore, error) { return r.kv, nil }

// hmacKey signs and verifies for every tenant. It is 32 bytes: a shorter HMAC
// key panics under GODEBUG=fips140=only.
type hmacKey []byte

func (k hmacKey) Sign(_ context.Context, _ string, payload []byte) (string, []byte, error) {
	m := hmac.New(sha256.New, k)
	m.Write(payload)
	return "test", m.Sum(nil), nil
}

func (k hmacKey) Verify(ctx context.Context, tenant, _ string, payload, sig []byte) error {
	_, want, err := k.Sign(ctx, tenant, payload)
	if err != nil {
		return err
	}
	if !hmac.Equal(want, sig) {
		return errors.New("test: mismatch")
	}
	return nil
}

func (hmacKey) EnsureKey(context.Context, string) error { return nil }

var key = hmacKey("admission-policy-key-0123456789a")

func newDocuments(t *testing.T) (*documents.Service, qrdbsdk.KVStore) {
	t.Helper()
	e, err := agentkinds.NewEngine(key)
	if err != nil {
		t.Fatal(err)
	}
	kv := qrdbsdk.NewMemoryKVStore()
	st, err := policy.NewStore(oneStore{kv}, e)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := documents.New(st, key, key)
	if err != nil {
		t.Fatal(err)
	}
	return svc, kv
}

// TestGate_DecidesFromSignedDocument proves the intake gate decides from the
// project's signed admission document in the store: no document admits an open
// project, a closed-intake document refuses it.
func TestGate_DecidesFromSignedDocument(t *testing.T) {
	ctx := context.Background()
	svc, _ := newDocuments(t)
	gate := admission.Gate{Docs: svc}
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
	var refused *admission.RefusedError
	if !errors.As(err, &refused) || !errors.Is(err, orchestration.ErrProjectParked) {
		t.Fatalf("closed intake: %v, want a RefusedError that is ErrProjectParked", err)
	}

	decision, err := svc.Evaluate(ctx, "acme", policy.KindIntake, "other", admission.Request{TenantID: "acme", ProjectID: "other"})
	if !errors.Is(err, policy.ErrNotFound) || decision.Allow {
		t.Errorf("absent document: %+v, %v, want ErrNotFound", decision, err)
	}
}

// TestGate_LegacyAdmissionDocumentKeepsDeciding: a project's intake document
// signed under the admission kind, before intake had its own, still reads back
// verified and decides as it did, closed or open; an intake document, once
// put, takes precedence.
func TestGate_LegacyAdmissionDocumentKeepsDeciding(t *testing.T) {
	ctx := context.Background()
	svc, kv := newDocuments(t)
	// A legacy document is one stored before intake had its own kind: it is
	// written straight to the store, since a put under admission is refused.
	storeLegacy := func(d policy.Document) {
		t.Helper()
		d.Tenant = "acme"
		sd, err := policy.Sign(ctx, key, d)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(sd)
		if err != nil {
			t.Fatal(err)
		}
		if err := kv.Put(ctx, "policy/admission/"+d.Name, raw); err != nil {
			t.Fatal(err)
		}
	}
	gate := admission.Gate{Docs: svc}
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
	err := gate.AdmitIntake(ctx, "acme", "proj-1", project, nil, task)
	var refused *admission.RefusedError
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

	storeLegacy(policy.Document{Kind: policy.KindAdmission, Name: "proj-2", Version: 1, Spec: json.RawMessage(`{"intake":"open"}`)})
	p2 := &orchestration.Project{ID: "proj-2", TenantID: "acme"}
	if err := gate.AdmitIntake(ctx, "acme", "proj-2", p2, nil, task); err != nil {
		t.Fatalf("open legacy document: %v, want admitted", err)
	}
}
