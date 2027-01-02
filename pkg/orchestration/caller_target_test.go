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
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// requireCrossTenant fails unless err is the typed cross-tenant refusal.
func requireCrossTenant(t *testing.T, err error) {
	t.Helper()
	var crossTenant *tenantctx.CrossTenantError
	if !errors.As(err, &crossTenant) {
		t.Fatalf("error = %v, want a CrossTenantError", err)
	}
}

// requireNoTasks fails when the namespace of any tenant holds a record.
func requireNoTasks(t *testing.T, kv *tenantRoutingTaskKV, tenants ...string) {
	t.Helper()
	for _, tenant := range tenants {
		keys, err := kv.List(ContextWithTenant(context.Background(), tenant), "")
		if err != nil {
			t.Fatalf("List(%s) error = %v", tenant, err)
		}
		if len(keys) != 0 {
			t.Errorf("the store of %s holds %v after a refusal, want nothing", tenant, keys)
		}
	}
}

// TestCreateTask_SubjectIsACaller pins that an authenticated subject alone is a
// caller of its own tenant, not a background job.
func TestCreateTask_SubjectIsACaller(t *testing.T) {
	t.Parallel()

	kv := newTenantRoutingTaskKV()
	svc := pagedTestService(t)
	svc.SetTaskStore(NewTaskStore(kv, NewProcessClaimArbiter()))

	_, err := svc.CreateTask(subjectContext("tenant-a"), &CreateTaskRequest{TenantID: "tenant-b", Subject: "work"})
	requireCrossTenant(t, err)
	requireNoTasks(t, kv, "", "tenant-a", "tenant-b")

	task, err := svc.CreateTask(subjectContext("tenant-a"), &CreateTaskRequest{TenantID: "tenant-a", Subject: "work"})
	if err != nil {
		t.Fatalf("CreateTask() for the own tenant error = %v", err)
	}
	if task.TenantID != "tenant-a" || task.CreatedBy != "caller" {
		t.Errorf("task tenant = %q author = %q, want tenant-a and caller", task.TenantID, task.CreatedBy)
	}
}

// TestCreateTask_RoutingTenantOfAnotherTenantIsForbidden pins that a caller
// whose request names its own tenant is refused when the context routes the
// store to another one: the record would be filed in that tenant's store.
func TestCreateTask_RoutingTenantOfAnotherTenantIsForbidden(t *testing.T) {
	t.Parallel()

	callers := map[string]context.Context{
		"central tenant": tenantctx.WithTenant(context.Background(), "tenant-a"),
		"identity":       identityContext("tenant-a"),
		"subject":        subjectContext("tenant-a"),
	}
	for name, caller := range callers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			kv := newTenantRoutingTaskKV()
			svc := pagedTestService(t)
			svc.SetTaskStore(NewTaskStore(kv, NewProcessClaimArbiter()))
			req := &CreateTaskRequest{TenantID: "tenant-a", Subject: "work"}

			_, err := svc.CreateTask(ContextWithTenant(caller, "tenant-b"), req)
			requireCrossTenant(t, err)
			requireNoTasks(t, kv, "", "tenant-a", "tenant-b")

			if _, err := svc.CreateTask(ContextWithTenant(caller, "tenant-a"), req); err != nil {
				t.Fatalf("CreateTask() routed to the own tenant error = %v", err)
			}
		})
	}
}

// TestStartJob_ForeignTenantIsForbidden pins that a job start checks the caller
// on both of its paths, the one that binds a task and the one that does not,
// also when the request names no project.
func TestStartJob_ForeignTenantIsForbidden(t *testing.T) {
	const owner, foreign = "tenant-b", "tenant-a"
	requests := map[string]StartJobRequest{
		"bound to a task":    {TenantID: owner, TaskID: "task-1", Description: "work"},
		"without a project":  {TenantID: owner, Description: "work"},
		"task, routed":       {TaskID: "task-1", Description: "work"},
		"no project, routed": {Description: "work"},
	}
	for name, req := range requests {
		t.Run(name, func(t *testing.T) {
			impl, tasks := newSpawnerService(t, owner)
			defer cancelAllJobs(impl)
			release := make(chan struct{})
			defer close(release)
			runner := blockingRunner("caller-target-runner", release)
			registerJobRunnerForTest(t, runner)
			req.Runner = runner.Name()
			background := ContextWithTenant(context.Background(), owner)
			if err := tasks.CreateTask(background, &Task{ID: "task-1", TenantID: owner, Subject: "work",
				Status: TaskStatusPending, Runner: runner.Name()}); err != nil {
				t.Fatalf("CreateTask() error = %v", err)
			}
			before, err := tasks.GetTask(background, owner, "task-1")
			if err != nil {
				t.Fatalf("GetTask() error = %v", err)
			}

			route := func(ctx context.Context) context.Context {
				if req.TenantID == "" {
					return ContextWithTenant(ctx, owner)
				}
				return ctx
			}
			for _, caller := range []context.Context{
				tenantctx.WithTenant(context.Background(), foreign), identityContext(foreign), subjectContext(foreign),
			} {
				_, err := impl.StartJob(route(caller), &req)
				requireCrossTenant(t, err)
			}
			after, err := tasks.GetTask(background, owner, "task-1")
			if err != nil {
				t.Fatalf("GetTask() error = %v", err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Errorf("a refused start changed the task: %+v, want %+v", after, before)
			}
			impl.jobs.Range(func(id, _ interface{}) bool {
				t.Errorf("a refused start left job %v running", id)
				return true
			})

			resp, err := impl.StartJob(route(identityContext(owner)), &req)
			if err != nil || resp.JobID == "" {
				t.Fatalf("StartJob() for the own tenant = %v, %v, want a job", resp, err)
			}
		})
	}
}

// TestStartJob_CallerKeepsTheExistingRefusals pins that the caller check leaves
// a start with no request or no tenant to the refusals it had.
func TestStartJob_CallerKeepsTheExistingRefusals(t *testing.T) {
	t.Parallel()

	impl, _ := newSpawnerService(t, "tenant-a")
	caller := identityContext("tenant-a")
	if _, err := impl.StartJob(caller, nil); !errors.Is(err, ErrAgentServiceUnavailable) {
		t.Errorf("StartJob(nil) error = %v, want ErrAgentServiceUnavailable", err)
	}
	for _, taskID := range []string{"", "task-1"} {
		if _, err := impl.StartJob(caller, &StartJobRequest{TaskID: taskID}); !errors.Is(err, ErrTenantIDRequired) {
			t.Errorf("StartJob() of task %q with no tenant error = %v, want ErrTenantIDRequired", taskID, err)
		}
	}
}
