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

package orchestration

import (
	"context"
	"errors"
	"testing"
)

// recordingIntakePolicy records each intake question and answers err.
type recordingIntakePolicy struct {
	calls     int
	tenantID  string
	projectID string
	runner    JobRunner
	task      *Task
	err       error
}

func (p *recordingIntakePolicy) AdmitIntake(_ context.Context, tenantID, projectID string, _ *Project, runner JobRunner, task *Task) error {
	p.calls++
	p.tenantID, p.projectID, p.runner, p.task = tenantID, projectID, runner, task
	return p.err
}

// TestIntakePolicy_DecidesBothDispatchPaths proves a set intake policy, not
// the Go default, decides task dispatch and unbound job starts, and its
// refusal is the dispatch path's answer.
func TestIntakePolicy_DecidesBothDispatchPaths(t *testing.T) {
	svc := newTestService(t)
	refusal := errors.New("admission document refuses")
	pol := &recordingIntakePolicy{err: refusal}
	svc.SetIntakePolicy(pol)
	ctx := context.Background()

	task := &Task{ID: "task-1", TenantID: "acme", ProjectID: "proj-1"}
	if err := svc.admitTaskDispatch(ctx, task); !errors.Is(err, refusal) {
		t.Fatalf("task dispatch: %v, want the policy's refusal", err)
	}
	if pol.calls != 1 || pol.tenantID != "acme" || pol.projectID != "proj-1" || pol.task != task || pol.runner != nil {
		t.Errorf("task dispatch asked %+v", pol)
	}

	runner := &fakeRunner{name: "intake-policy-test"}
	registerJobRunnerForTest(t, runner)
	err := svc.admitUnboundJob(ctx, &StartJobRequest{TenantID: "acme", ProjectID: "proj-2", Runner: runner.Name()})
	if !errors.Is(err, refusal) {
		t.Fatalf("unbound job: %v, want the policy's refusal", err)
	}
	if pol.calls != 2 || pol.projectID != "proj-2" || pol.runner == nil || pol.task != nil {
		t.Errorf("unbound job asked %+v", pol)
	}
}

// TestIntakePolicy_UnsetIsTheGoDefault proves a service without a policy
// decides with admitIntake: a project the store does not hold admits.
func TestIntakePolicy_UnsetIsTheGoDefault(t *testing.T) {
	svc := newTestService(t)
	svc.SetIntakePolicy(nil)
	if err := svc.admitTaskDispatch(context.Background(), &Task{ID: "t", TenantID: "acme", ProjectID: "p"}); err != nil {
		t.Errorf("no policy: %v", err)
	}
}
