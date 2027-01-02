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
