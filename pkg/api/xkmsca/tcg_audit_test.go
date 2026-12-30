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

package xkmsca

import (
	"context"
	"sync"
	"testing"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// recordingAuditLogger keeps every event it is given; every other
// AuditLogger method is the nil embedded interface and is never called.
type recordingAuditLogger struct {
	iam.AuditLogger
	mu     sync.Mutex
	events []*iam.AuditEvent
}

func (r *recordingAuditLogger) LogAsync(event *iam.AuditEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *recordingAuditLogger) Log(_ context.Context, event *iam.AuditEvent) error {
	r.LogAsync(event)
	return nil
}

func (r *recordingAuditLogger) recorded() []*iam.AuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*iam.AuditEvent(nil), r.events...)
}

type recordingAuditSource struct{ logger *recordingAuditLogger }

func (s recordingAuditSource) GetAuditLogger(context.Context) (iam.AuditLogger, error) {
	return s.logger, nil
}

func auditTestCaller(tenant string) context.Context {
	return auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), tenant), interfaces.Subject{
		ID: "operator-9", Username: "operator", UserID: 9, TenantID: tenant,
		Roles: []string{"admin"}, Authenticated: true,
	})
}

// TestXKMSTCGCAServicer_AuditsTheEKAndAKRefusal: the servicer's EK and AK
// refusals, the evidence refusal and the tenant refusal alike, each write one
// event naming the principal, the flavor and the requested tenant binding.
// The caller sees the same refusal.
func TestXKMSTCGCAServicer_AuditsTheEKAndAKRefusal(t *testing.T) {
	pubDER, cert := tcgTestKeyAndCert(t)
	logger := &recordingAuditLogger{}
	svc := New(&fakeTCGCA{cert: cert}, "", WithAudit(recordingAuditSource{logger: logger}))
	tcg, ok := svc.(xkmstransport.TCGCAService)
	require.True(t, ok)

	system := auditTestCaller(tenantctx.SystemTenantID)
	_, err := tcg.IssueEKCertificate(system, &xkmstransport.IssueEKCertificateRequest{CommonName: "dev-ek", EKPublicKey: pubDER, TenantID: tenantctx.SystemTenantID})
	var evidence *XKMSCATCGEvidenceRequiredError
	require.ErrorAs(t, err, &evidence)

	_, err = tcg.IssueAKCertificate(auditTestCaller("tenant-a"), &xkmstransport.IssueAKCertificateRequest{CommonName: "dev-ak", PublicKey: pubDER})
	require.ErrorIs(t, err, ErrXKMSCATCGTenantUnsupported)

	// A validation error is not a refusal and records nothing.
	_, err = tcg.IssueEKCertificate(system, &xkmstransport.IssueEKCertificateRequest{EKPublicKey: pubDER})
	require.ErrorIs(t, err, ErrXKMSCAMissingCommonName)

	events := logger.recorded()
	require.Len(t, events, 2)
	for i, want := range []struct{ flavor, subject, tenant, requested string }{
		{service.DeviceIdentityTypeEK, "dev-ek", tenantctx.SystemTenantID, tenantctx.SystemTenantID},
		{service.DeviceIdentityTypeAK, "dev-ak", "tenant-a", ""},
	} {
		event := events[i]
		assert.Equal(t, "certificate.device_identity.refused", event.Action)
		assert.Equal(t, iam.AuditOutcomeDenied, event.Outcome)
		assert.Equal(t, want.tenant, event.TenantID)
		require.NotNil(t, event.Actor)
		assert.Equal(t, "operator", event.Actor.Username)
		assert.Equal(t, "9", event.Actor.UserID)
		require.NotNil(t, event.Resource)
		assert.Equal(t, want.subject, event.Resource.ID)
		assert.Equal(t, want.flavor, event.Details["type"])
		assert.Equal(t, want.requested, event.Details["requested_tenant"])
	}
}
