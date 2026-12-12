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

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	admissionpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/admission"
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

	closed := policy.Document{Kind: policy.KindAdmission, Name: "proj-1", Version: 1, Spec: json.RawMessage(`{"intake":"closed"}`)}
	if _, err := svc.Put(ctx, "acme", closed); err != nil {
		t.Fatalf("put: %v", err)
	}
	err := gate.AdmitIntake(ctx, "acme", "proj-1", project, nil, task)
	var refused *admissionpolicy.RefusedError
	if !errors.As(err, &refused) || !errors.Is(err, orchestration.ErrProjectParked) {
		t.Fatalf("closed intake: %v, want a RefusedError that is ErrProjectParked", err)
	}

	decision, err := svc.Evaluate(ctx, "acme", policy.KindAdmission, "other", admissionpolicy.Request{TenantID: "acme", ProjectID: "other"})
	if !errors.Is(err, policy.ErrNotFound) || decision.Allow {
		t.Errorf("absent document: %+v, %v, want ErrNotFound", decision, err)
	}
}
