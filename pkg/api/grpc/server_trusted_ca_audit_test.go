// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package grpc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// caRefusalAuditLogger keeps every event it is given; every other
// AuditLogger method is the nil embedded interface and is never called.
type caRefusalAuditLogger struct {
	iam.AuditLogger
	mu     sync.Mutex
	events []*iam.AuditEvent
}

func (r *caRefusalAuditLogger) LogAsync(event *iam.AuditEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *caRefusalAuditLogger) Log(_ context.Context, event *iam.AuditEvent) error {
	r.LogAsync(event)
	return nil
}

func (r *caRefusalAuditLogger) recorded() []*iam.AuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*iam.AuditEvent(nil), r.events...)
}

func (r *caRefusalAuditLogger) GetAuditLogger(context.Context) (iam.AuditLogger, error) {
	return r, nil
}

// auditedCAFacade is deviceCertFacade with an audit log.
type auditedCAFacade struct {
	deviceCertFacade
	logger *caRefusalAuditLogger
}

func (f *auditedCAFacade) GetAuditLogger(ctx context.Context) (iam.AuditLogger, error) {
	return f.logger.GetAuditLogger(ctx)
}

// requireOneRefusalEvent checks that logger holds exactly one device identity
// refusal, naming the token's principal, the flavor, the device and the
// requested tenant binding.
func requireOneRefusalEvent(t *testing.T, logger *caRefusalAuditLogger, flavor, subject, requested string) {
	t.Helper()
	events := logger.recorded()
	require.Len(t, events, 1)
	event := events[0]
	assert.Equal(t, "certificate.device_identity.refused", event.Action)
	assert.Equal(t, iam.AuditOutcomeDenied, event.Outcome)
	require.NotNil(t, event.Actor)
	assert.Equal(t, "alice", event.Actor.Username)
	require.NotNil(t, event.Resource)
	assert.Equal(t, subject, event.Resource.ID)
	assert.Equal(t, flavor, event.Details["type"])
	assert.Equal(t, requested, event.Details["requested_tenant"])
}

func grpcTestPublicKeyDER(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return der
}

// TestTrustedCAListener_AuditsTheEKAndAKRefusal: an EK or AK request over the
// gRPC TrustedCAService, on IssueEKCertificate, IssueAKCertificate or
// IssueDeviceIdentity, leaves exactly one refusal event naming the principal
// and the requested binding.
func TestTrustedCAListener_AuditsTheEKAndAKRefusal(t *testing.T) {
	pubDER := grpcTestPublicKeyDER(t)

	t.Run("IssueEKCertificate", func(t *testing.T) {
		logger := &caRefusalAuditLogger{}
		ca := xkmsca.New(testca.New(t, "grpc-ca-audit-ek"), "example.test", xkmsca.WithAudit(logger))
		client := dialTrustedCA(t, &auditedCAFacade{deviceCertFacade: deviceCertFacade{trustedCAFacade: trustedCAFacade{ca: ca}}, logger: logger}, certsGenerate)
		_, err := client.IssueEKCertificate(asTenant(tenantctx.SystemTenantID), &pb.TrustedCAIssueEKCertificateRequest{
			CommonName: "dev-ek", EkPublicKey: pubDER, TenantId: tenantctx.SystemTenantID,
		})
		wantGRPCCode(t, err, codes.Unimplemented)
		requireOneRefusalEvent(t, logger, service.DeviceIdentityTypeEK, "dev-ek", tenantctx.SystemTenantID)
	})

	t.Run("IssueAKCertificate", func(t *testing.T) {
		logger := &caRefusalAuditLogger{}
		ca := xkmsca.New(testca.New(t, "grpc-ca-audit-ak"), "example.test", xkmsca.WithAudit(logger))
		client := dialTrustedCA(t, &auditedCAFacade{deviceCertFacade: deviceCertFacade{trustedCAFacade: trustedCAFacade{ca: ca}}, logger: logger}, certsGenerate)
		_, err := client.IssueAKCertificate(asTenant("acme"), &pb.TrustedCAIssueAKCertificateRequest{
			CommonName: "dev-ak", PublicKey: pubDER, TenantId: "acme",
		})
		require.Error(t, err)
		requireOneRefusalEvent(t, logger, service.DeviceIdentityTypeAK, "dev-ak", "acme")
	})

	for _, kind := range []string{service.DeviceIdentityTypeEK, service.DeviceIdentityTypeAK} {
		t.Run("IssueDeviceIdentity "+kind, func(t *testing.T) {
			logger := &caRefusalAuditLogger{}
			var reached atomic.Bool
			svc := &auditedCAFacade{deviceCertFacade: deviceCertFacade{certs: &mockCertificateService{
				IssueDeviceIdentityFunc: func(context.Context, *service.IssueDeviceIdentityRequest) (*service.IssueDeviceIdentityResponse, error) {
					reached.Store(true)
					return nil, nil
				},
			}}, logger: logger}
			client := dialTrustedCA(t, svc, certsGenerate)
			_, err := client.IssueDeviceIdentity(asTenant("acme"), &pb.TrustedCAIssueDeviceIdentityRequest{
				Type: kind, DeviceId: "dev-" + kind, TenantId: "acme",
			})
			wantGRPCCode(t, err, codes.Unimplemented)
			requireOneRefusalEvent(t, logger, kind, "dev-"+kind, "acme")
			assert.False(t, reached.Load(), "the certificate service is not called")
		})
	}
}
