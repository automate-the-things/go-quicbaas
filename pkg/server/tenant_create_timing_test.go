// Copyright (c) 2026 Jeremy Hahn

//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

package server

import (
	"context"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
)

// phaseClock records how long each tenant-create phase took.
type phaseClock struct {
	mu     sync.Mutex
	phases map[string]time.Duration
}

func (c *phaseClock) time(name string, fn func() error) error {
	start := time.Now()
	err := fn()
	c.mu.Lock()
	c.phases[name] += time.Since(start)
	c.mu.Unlock()
	return err
}

type timedQRDBProvisioner struct {
	iam.QRDBTenantProvisioner
	clock *phaseClock
}

func (p *timedQRDBProvisioner) CreateTenant(ctx context.Context, id, name, isolationType string, opts ...qrdbsdk.CreateTenantOption) error {
	return p.clock.time("qrdb engine tenant create", func() error {
		return p.QRDBTenantProvisioner.CreateTenant(ctx, id, name, isolationType, opts...)
	})
}

type timedRoleSeeder struct {
	iam.TenantRoleSeeder
	clock *phaseClock
}

func (s *timedRoleSeeder) SeedBuiltInRoles(ctx context.Context, tenantID string) error {
	return s.clock.time("built-in role seeding", func() error {
		return s.TenantRoleSeeder.SeedBuiltInRoles(ctx, tenantID)
	})
}

type timedPromptSeeder struct {
	iam.TenantPromptSeeder
	clock *phaseClock
}

func (s *timedPromptSeeder) SeedTenant(ctx context.Context, tenantID string) error {
	return s.clock.time("prompt seeding", func() error {
		return s.TenantPromptSeeder.SeedTenant(ctx, tenantID)
	})
}

// TestTenantCreateTiming_Standalone times one CreateTenant on an embedded
// standalone server, end to end and per phase. The phase seams the server
// wires into the tenant manager are re-wired with timing wrappers around the
// same implementations; whatever CreateTenant does outside them (existence
// check, tenant record, created observers) is reported as the remainder.
func TestTenantCreateTiming_Standalone(t *testing.T) {
	saveAndRestoreSeams(t)

	srv := withTempServer(t)
	srv.config.Server.Embedded = true
	srv.config.Server.Mode = config.ServerModeStandalone
	srv.config.KMS.Enabled = true

	require.NoError(t, srv.Start(), "embedded standalone Start must succeed")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})

	require.NotNil(t, srv.iamComponents, "IAM must be initialised")
	tm, ok := srv.iamComponents.GetTenantManager().(*iam.DefaultTenantManager)
	require.True(t, ok, "tenant manager must be the default implementation")

	clock := &phaseClock{phases: map[string]time.Duration{}}
	node := srv.getQRDBNode()
	require.NotNil(t, node)
	svcs := node.Services()
	require.NotNil(t, svcs)
	require.NotNil(t, svcs.Tenant)
	tm.SetQRDBTenantProvisioner(&timedQRDBProvisioner{
		QRDBTenantProvisioner: newQRDBTenantProvisionerAdapter(svcs.Tenant), clock: clock,
	})
	tm.SetRoleSeeder(&timedRoleSeeder{
		TenantRoleSeeder: qrdbadapter.WrapRole(srv.iamComponents.GetIdentityStore()), clock: clock,
	})
	if srv.promptSeeder != nil {
		tm.SetPromptSeeder(&timedPromptSeeder{TenantPromptSeeder: srv.promptSeeder, clock: clock})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	start := time.Now()
	_, err := tm.CreateTenant(ctx, iam.CreateTenantOptions{
		ID: "timing-tenant", Name: "timing tenant",
		EngineOptions: []qrdbsdk.CreateTenantOption{fixtureFirstAdmin()},
	})
	total := time.Since(start)
	require.NoError(t, err)

	var accounted time.Duration
	for _, name := range []string{"qrdb engine tenant create", "built-in role seeding", "prompt seeding"} {
		d := clock.phases[name]
		accounted += d
		t.Logf("phase %-28s %v", name, d)
	}
	t.Logf("phase %-28s %v", "remainder (record, observers)", total-accounted)
	t.Logf("phase %-28s %v", "total", total)
}
