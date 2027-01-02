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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantRecordingPublisher records the tenant each event is published in.
type tenantRecordingPublisher struct {
	tenants []string
}

func (p *tenantRecordingPublisher) Publish(ctx context.Context, _ string, _ []byte) error {
	tenant, err := tenantctx.FromContext(ctx, "test.publish")
	if err != nil {
		return err
	}
	p.tenants = append(p.tenants, tenant)
	return nil
}

// An event of a background loop, whose context names no tenant, is published in
// the tenant it speaks about. One raised under an authenticated tenant is
// published for that tenant and for no other.
func TestPublishEvent_InTheTenantItSpeaksAbout(t *testing.T) {
	t.Parallel()

	_, impl := newTaskServiceWithStore(t, NewInMemoryTaskStore())
	pub := &tenantRecordingPublisher{}
	impl.SetMessaging(pub)

	impl.publishEvent(context.Background(), "tenant-1", "task_created", nil)
	impl.publishEvent(tenantctx.WithTenant(context.Background(), "tenant-1"), "tenant-1", "task_created", nil)
	impl.publishEvent(tenantctx.WithTenant(context.Background(), "tenant-2"), "tenant-1", "task_created", nil)
	impl.publishEvent(tenantctx.WithSystem(context.Background()), "tenant-1", "task_created", nil)

	assert.Equal(t, []string{"tenant-1", "tenant-1"}, pub.tenants)
}

// A caller that names another tenant creates no task and raises no event, even
// when the request's tenant was bound as the routing tenant.
func TestCreateTask_OtherTenantRefused(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	svc, impl := newTaskServiceWithStore(t, store)
	pub := &tenantRecordingPublisher{}
	impl.SetMessaging(pub)
	routed := ContextWithTenant(context.Background(), "tenant-1")
	req := &CreateTaskRequest{TenantID: "tenant-1", Subject: "work"}

	_, err := svc.CreateTask(tenantctx.WithTenant(routed, "tenant-2"), req)
	var cross *tenantctx.CrossTenantError
	require.ErrorAs(t, err, &cross)
	assert.Empty(t, pub.tenants)
	tasks, err := store.ListTasks(routed, "tenant-1", nil)
	require.NoError(t, err)
	assert.Empty(t, tasks)

	_, err = svc.CreateTask(tenantctx.WithTenant(routed, "tenant-1"), req)
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-1"}, pub.tenants)
}

// A caller known only by its authenticated identity is held to the tenant of
// that identity: it is not taken for a background job.
func TestCreateTask_IdentityOfOtherTenantRefused(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	svc, impl := newTaskServiceWithStore(t, store)
	pub := &tenantRecordingPublisher{}
	impl.SetMessaging(pub)
	routed := ContextWithTenant(context.Background(), "tenant-1")
	caller := func(tenant string) context.Context {
		return qrdbsdk.WithIdentity(routed, &qrdbsdk.Identity{Subject: "caller", TenantID: tenant})
	}
	req := &CreateTaskRequest{TenantID: "tenant-1", Subject: "work"}

	_, err := svc.CreateTask(caller("tenant-2"), req)
	var cross *tenantctx.CrossTenantError
	require.ErrorAs(t, err, &cross)
	impl.publishEvent(caller("tenant-2"), "tenant-1", "task.created", nil)
	assert.Empty(t, pub.tenants)
	tasks, err := store.ListTasks(routed, "tenant-1", nil)
	require.NoError(t, err)
	assert.Empty(t, tasks)

	_, err = svc.CreateTask(caller("tenant-1"), req)
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-1"}, pub.tenants)
}
