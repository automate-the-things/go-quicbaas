//go:build mcp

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

package mcp

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"sync"
	"testing"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// tcgRefusalAuditLog keeps every event it is given; every other AuditLogger
// method is the nil embedded interface and is never called.
type tcgRefusalAuditLog struct {
	iam.AuditLogger
	mu     sync.Mutex
	events []*iam.AuditEvent
}

func (l *tcgRefusalAuditLog) LogAsync(event *iam.AuditEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *tcgRefusalAuditLog) Log(_ context.Context, event *iam.AuditEvent) error {
	l.LogAsync(event)
	return nil
}

func (l *tcgRefusalAuditLog) GetAuditLogger(context.Context) (iam.AuditLogger, error) {
	return l, nil
}

func (l *tcgRefusalAuditLog) recorded() []*iam.AuditEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*iam.AuditEvent(nil), l.events...)
}

func mcpAuditCaller(tenant string) context.Context {
	return auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), tenant), interfaces.Subject{
		ID: "operator-9", Username: "operator", UserID: 9, TenantID: tenant, Authenticated: true,
	})
}

func requireOneMCPRefusalEvent(t *testing.T, log *tcgRefusalAuditLog, flavor, subject, requested string) {
	t.Helper()
	events := log.recorded()
	require.Len(t, events, 1)
	event := events[0]
	assert.Equal(t, "certificate.device_identity.refused", event.Action)
	assert.Equal(t, iam.AuditOutcomeDenied, event.Outcome)
	require.NotNil(t, event.Actor)
	assert.Equal(t, "operator", event.Actor.Username)
	assert.Equal(t, "9", event.Actor.UserID)
	require.NotNil(t, event.Resource)
	assert.Equal(t, subject, event.Resource.ID)
	assert.Equal(t, flavor, event.Details["type"])
	assert.Equal(t, requested, event.Details["requested_tenant"])
}

// TestTCGCAHandlersAuditTheRefusalOnce: an EK or AK request on the MCP tools,
// the xkms.ca.tcg.* tools and the device identity tool alike, leaves exactly
// one event naming the principal and the requested binding.
func TestTCGCAHandlersAuditTheRefusalOnce(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	pub := base64.StdEncoding.EncodeToString(der)

	newRegistry := func(t *testing.T, log *tcgRefusalAuditLog) *ToolRegistry {
		registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
		registry.SetCAService(xkmsca.New(testca.New(t, "mcp-tcg-audit-ca"), "example.test", xkmsca.WithAudit(log)))
		return registry
	}

	t.Run("ek tool", func(t *testing.T) {
		log := &tcgRefusalAuditLog{}
		_, err := newRegistry(t, log).handleTCGCAIssueEKCert(mcpAuditCaller(tenantctx.SystemTenantID), map[string]interface{}{
			"common_name": "dev-ek", "ek_public_key": pub, "tenant_id": tenantctx.SystemTenantID,
		})
		var evidence *xkmsca.XKMSCATCGEvidenceRequiredError
		require.ErrorAs(t, err, &evidence)
		requireOneMCPRefusalEvent(t, log, service.DeviceIdentityTypeEK, "dev-ek", tenantctx.SystemTenantID)
	})

	t.Run("ak tool", func(t *testing.T) {
		log := &tcgRefusalAuditLog{}
		_, err := newRegistry(t, log).handleTCGCAIssueAKCert(mcpAuditCaller("tenant-a"), map[string]interface{}{
			"common_name": "dev-ak", "public_key": pub, "tenant_id": "tenant-a",
		})
		require.ErrorIs(t, err, xkmsca.ErrXKMSCATCGTenantUnsupported)
		requireOneMCPRefusalEvent(t, log, service.DeviceIdentityTypeAK, "dev-ak", "tenant-a")
	})

	t.Run("device identity tool", func(t *testing.T) {
		log := &tcgRefusalAuditLog{}
		certs := service.NewCertificateService(struct{ xkmstransport.Client }{}, service.WithCertificateAudit(log))
		registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
		_, err := registry.handleCertificateDeviceIdentity(mcpAuditCaller(tenantctx.SystemTenantID), certs, map[string]interface{}{
			"type": service.DeviceIdentityTypeEK, "device_id": "dev-id", "ek_pub": pub,
		})
		var evidence *service.DeviceIdentityEvidenceRequiredError
		require.ErrorAs(t, err, &evidence)
		requireOneMCPRefusalEvent(t, log, service.DeviceIdentityTypeEK, "dev-id", "")
	})
}
