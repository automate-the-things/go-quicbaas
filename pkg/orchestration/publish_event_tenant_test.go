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

// An event is published in the tenant it speaks about, whether the context
// it is raised under names no tenant or another one.
func TestPublishEvent_InTheTenantItSpeaksAbout(t *testing.T) {
	t.Parallel()

	_, impl := newTaskServiceWithStore(t, NewInMemoryTaskStore())
	pub := &tenantRecordingPublisher{}
	impl.SetMessaging(pub)

	impl.publishEvent(context.Background(), "tenant-1", "task_created", nil)
	impl.publishEvent(tenantctx.WithTenant(context.Background(), "tenant-2"), "tenant-1", "task_created", nil)

	require.Len(t, pub.tenants, 2)
	assert.Equal(t, []string{"tenant-1", "tenant-1"}, pub.tenants)
}
