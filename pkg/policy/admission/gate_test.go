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

package admission

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// fakeDocs records what the gate asked and answers decision or err.
type fakeDocs struct {
	tenant, name string
	kind         policy.Kind
	input        any
	decision     policy.Decision
	err          error
}

func (f *fakeDocs) Evaluate(_ context.Context, tenant string, kind policy.Kind, name string, input any) (policy.Decision, error) {
	f.tenant, f.kind, f.name, f.input = tenant, kind, name, input
	return f.decision, f.err
}

// fakeStored answers whether the retired admission document is stored.
type fakeStored struct {
	present bool
	err     error
}

func (f fakeStored) Present(_ context.Context, _ string, kind policy.Kind, _ string) (bool, error) {
	if kind != policy.KindAdmission {
		return false, nil
	}
	return f.present, f.err
}

func TestGate_AsksForTheProjectsAdmissionDocument(t *testing.T) {
	docs := &fakeDocs{decision: policy.Decision{Allow: true}}
	task := &orchestration.Task{ID: "t1"}
	if err := (Gate{Docs: docs}).AdmitIntake(context.Background(), "acme", "proj-1", nil, nil, task); err != nil {
		t.Fatalf("allowed: %v", err)
	}
	req, ok := docs.input.(Request)
	if docs.tenant != "acme" || docs.kind != policy.KindIntake || docs.name != "proj-1" || !ok || req.Task != task || req.ProjectID != "proj-1" {
		t.Errorf("asked tenant=%q kind=%q name=%q input=%+v", docs.tenant, docs.kind, docs.name, docs.input)
	}
}

func TestGate_Decisions(t *testing.T) {
	parked := &orchestration.Project{ID: "proj-1", TenantID: "acme", Parked: true, ParkedAt: time.Now()}
	open := &orchestration.Project{ID: "proj-1", TenantID: "acme"}
	task := &orchestration.Task{ID: "t1"}
	cases := []struct {
		name    string
		gate    Gate
		project *orchestration.Project
		parked  bool // the refusal unwraps to ErrProjectParked
		refused bool
	}{
		{"no documents, open project admits", Gate{}, open, false, false},
		{"no documents, parked project is the Go default's refusal", Gate{}, parked, true, true},
		{"absent document, open project admits", Gate{Docs: &fakeDocs{err: policy.ErrNotFound}}, open, false, false},
		{"absent document, parked project refused", Gate{Docs: &fakeDocs{err: policy.ErrNotFound}}, parked, true, true},
		{"denying document refuses", Gate{Docs: &fakeDocs{decision: policy.Decision{Reason: "intake closed"}}}, open, true, true},
		{"allowing document admits", Gate{Docs: &fakeDocs{decision: policy.Decision{Allow: true}}}, open, false, false},
		{"unverifiable document fails closed", Gate{Docs: &fakeDocs{err: policy.ErrBadSignature}}, open, false, true},
		{"unavailable document service fails closed", Gate{Docs: &fakeDocs{err: errors.New("policy documents unavailable")}}, open, false, true},
		{"absent intake, none under the retired kind admits", Gate{Docs: &fakeDocs{err: policy.ErrNotFound}, Stored: fakeStored{}}, open, false, false},
		{"absent intake, a document under the retired kind refuses", Gate{Docs: &fakeDocs{err: policy.ErrNotFound}, Stored: fakeStored{present: true}}, open, true, true},
		{"absent intake, an unreadable store fails closed", Gate{Docs: &fakeDocs{err: policy.ErrNotFound}, Stored: fakeStored{err: errors.New("store down")}}, open, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.gate.AdmitIntake(context.Background(), "acme", "proj-1", tc.project, nil, task)
			if (err != nil) != tc.refused {
				t.Fatalf("err = %v, refused want %v", err, tc.refused)
			}
			if errors.Is(err, orchestration.ErrProjectParked) != tc.parked {
				t.Errorf("err = %v, ErrProjectParked want %v", err, tc.parked)
			}
		})
	}
}

func TestGate_RefusedErrorNamesTheProject(t *testing.T) {
	err := (Gate{Docs: &fakeDocs{decision: policy.Decision{Reason: "intake closed"}}}).
		AdmitIntake(context.Background(), "acme", "proj-1", nil, nil, nil)
	var refused *RefusedError
	if !errors.As(err, &refused) || refused.TenantID != "acme" || refused.ProjectID != "proj-1" || refused.Reason != "intake closed" {
		t.Fatalf("err = %#v", err)
	}
}
