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
	"crypto/x509/pkix"
	"encoding/pem"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"

	"github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// The xkms.ca.* tools serve through the same xkmsca adapter as the REST CA
// routes, so each returns the servicer's result instead of
// OperationNotSupported (go-quicbaas#1631).
func TestTrustedCATools_ServeThroughTheSharedServicer(t *testing.T) {
	servicer := xkmsca.New(testca.New(t, "mcp-ca"), "example.test")
	registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
	registry.SetCAService(servicer)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	// Read-only verbs return exactly what the servicer (and so REST) returns.
	wantBundle, err := servicer.GetCABundle(ctx, &transport.GetCABundleRequest{})
	require.NoError(t, err)
	gotBundle, err := registry.handleTrustedCAGetBundle(ctx, map[string]interface{}{})
	require.NoError(t, err)
	assert.Equal(t, mustMarshalResult(t, wantBundle), gotBundle)

	wantCert, err := servicer.GetCACertificate(ctx, &transport.GetCACertificateRequest{})
	require.NoError(t, err)
	gotCert, err := registry.handleTrustedCAGetCert(ctx, map[string]interface{}{})
	require.NoError(t, err)
	assert.Equal(t, mustMarshalResult(t, wantCert), gotCert)

	// Issue, sign, revoke and check: a full round trip through the tools.
	issued, err := registry.handleTrustedCAIssueCert(ctx, map[string]interface{}{
		"profile": "client", "common_name": "bob", "validity_days": 1, "tenant_id": "tenant-a",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, caResultField(t, issued, "certificate_pem"))

	signed, err := registry.handleTrustedCASignCSR(ctx, map[string]interface{}{
		"csr_pem": newMCPTestCSR(t), "profile": "client", "tenant_id": "tenant-a",
	})
	require.NoError(t, err)
	serial, ok := caResultField(t, signed, "serial_number").(string)
	require.True(t, ok)
	require.NotEmpty(t, serial)

	revoked, err := registry.handleTrustedCAIsRevoked(ctx, map[string]interface{}{"serial_number": serial})
	require.NoError(t, err)
	assert.Equal(t, false, caResultField(t, revoked, "revoked"))

	_, err = registry.handleTrustedCARevokeCert(ctx, map[string]interface{}{"serial_number": serial, "reason": 1})
	require.NoError(t, err)

	revoked, err = registry.handleTrustedCAIsRevoked(ctx, map[string]interface{}{"serial_number": serial})
	require.NoError(t, err)
	assert.Equal(t, true, caResultField(t, revoked, "revoked"))

	crl, err := registry.handleTrustedCAGenerateCRL(ctx, map[string]interface{}{})
	require.NoError(t, err)
	assert.NotEmpty(t, caResultField(t, crl, "crl_pem"))
}

// Another tenant's issuance is refused by the shared servicer's tenant check.
func TestTrustedCATools_RefuseAnotherTenant(t *testing.T) {
	registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
	registry.SetCAService(xkmsca.New(testca.New(t, "mcp-ca-tenant"), "example.test"))
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	_, err := registry.handleTrustedCAIssueCert(ctx, map[string]interface{}{
		"profile": "client", "common_name": "bob", "validity_days": 1, "tenant_id": "tenant-b",
	})
	require.Error(t, err)
}

// TestTrustedCATools_TenantRefusalIsNotFound pins that a CA tenant refusal
// answers not-found over MCP, as on REST: another tenant's CA, or a
// certificate another tenant issued, looks like one that does not exist.
func TestTrustedCATools_TenantRefusalIsNotFound(t *testing.T) {
	registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
	registry.SetCAService(xkmsca.New(testca.New(t, "mcp-ca-tenant-nf"), "example.test"))
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")
	ctxB := tenantctx.WithTenant(context.Background(), "tenant-b")
	notFound := toolErrorCodeOf(qberrors.ErrNotFound)

	_, err := registry.ExecuteTool(ctxA, "xkms.ca.issueCert", map[string]interface{}{
		"profile": "client", "common_name": "bob", "validity_days": 1, "tenant_id": "tenant-b",
	})
	require.Error(t, err)
	assert.Equal(t, notFound, toolErrorCode(err), "issueCert: %v", err)

	_, err = registry.ExecuteTool(ctxA, "xkms.ca.signCSR", map[string]interface{}{
		"csr_pem": newMCPTestCSR(t), "profile": "client", "tenant_id": "tenant-b",
	})
	require.Error(t, err)
	assert.Equal(t, notFound, toolErrorCode(err), "signCSR: %v", err)

	_, err = registry.ExecuteTool(ctxA, "xkms.ca.generateCRL", map[string]interface{}{"tenant_id": "tenant-b"})
	require.Error(t, err)
	assert.Equal(t, notFound, toolErrorCode(err), "generateCRL: %v", err)
	_, err = registry.ExecuteTool(ctxA, "xkms.ca.generateCRL", map[string]interface{}{"tenant_id": "tenant-a"})
	require.NoError(t, err)

	issued, err := registry.ExecuteTool(ctxA, "xkms.ca.issueCert", map[string]interface{}{
		"profile": "client", "common_name": "alice", "validity_days": 1, "tenant_id": "tenant-a",
	})
	require.NoError(t, err)
	serial, ok := caResultField(t, issued, "serial_number").(string)
	require.True(t, ok)
	require.NotEmpty(t, serial)

	_, err = registry.ExecuteTool(ctxB, "xkms.ca.revokeCert", map[string]interface{}{
		"serial_number": serial, "reason": 1,
	})
	require.Error(t, err)
	assert.Equal(t, notFound, toolErrorCode(err), "revokeCert: %v", err)
}

func TestCAService_SetterRacesWithGetter(t *testing.T) {
	registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
	svc := xkmsca.New(testca.New(t, "mcp-ca-race"), "example.test")

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				registry.SetCAService(svc)
				registry.SetCAService(nil)
			}
		}()
	}
	var bad atomic.Int64
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				got, err := registry.caService()
				if (got == nil) == (err == nil) {
					bad.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	assert.Zero(t, bad.Load(), "caService returned (nil, nil) or (svc, err)")
}

func TestXKMSCAIssueCert_UnsupportedAlgorithmIsInvalidInput(t *testing.T) {
	registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
	registry.SetCAService(xkmsca.New(testca.New(t, "mcp-ca-alg"), "example.test"))
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	_, err := registry.ExecuteTool(ctx, "xkms.ca.issueCert", map[string]interface{}{
		"profile": "client", "common_name": "bob", "validity_days": 1,
		"tenant_id": "tenant-a", "algorithm": "rot13-9000",
	})
	require.Error(t, err)
	assert.Equal(t, toolErrorCodeOf(qberrors.ErrInvalidInput), toolErrorCode(err),
		"an unsupported key algorithm is the caller's input, not an internal fault: %v", err)
}

// TestXKMSCAIssueCert_RefusesServiceKind pins that the MCP CA tools, built
// with RefuseServiceKind, never mint a service-kind SPIFFE identity: a
// "server" profile is permission denied, a "client" profile issues.
func TestXKMSCAIssueCert_RefusesServiceKind(t *testing.T) {
	registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
	registry.SetCAService(xkmsca.New(testca.New(t, "mcp-ca"), "example.test", xkmsca.RefuseServiceKind()))
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	_, err := registry.ExecuteTool(ctx, "xkms.ca.issueCert", map[string]interface{}{
		"profile": "server", "common_name": "svc.example.test", "validity_days": 1,
		"tenant_id": "tenant-a",
	})
	require.Error(t, err)
	assert.Equal(t, toolErrorCodeOf(qberrors.ErrForbidden), toolErrorCode(err),
		"a service-kind issuance over MCP is permission denied: %v", err)

	out, err := registry.ExecuteTool(ctx, "xkms.ca.issueCert", map[string]interface{}{
		"profile": "client", "common_name": "bob", "validity_days": 1,
		"tenant_id": "tenant-a",
	})
	require.NoError(t, err)
	require.NotNil(t, out)
}

// TestXKMSCAIssueCert_ProfileIsOptional: with no profile the adapter decides.
// Without a SPIFFE trust domain the CA applies its default; with one, the
// identity would be a service one, which certs:generate does not grant.
func TestXKMSCAIssueCert_ProfileIsOptional(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	args := map[string]interface{}{"common_name": "bob", "validity_days": 1}
	issue := func(trustDomain string) (interface{}, error) {
		registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
		registry.SetCAService(xkmsca.New(testca.New(t, "mcp-ca-profile"), trustDomain, xkmsca.RefuseServiceKind()))
		return registry.ExecuteTool(ctx, "xkms.ca.issueCert", args)
	}

	out, err := issue("")
	require.NoError(t, err)
	assert.NotEmpty(t, caResultField(t, out, "certificate_pem"))

	_, err = issue("example.test")
	require.Error(t, err)
	assert.Equal(t, toolErrorCodeOf(qberrors.ErrForbidden), toolErrorCode(err), "%v", err)
}

// TestXKMSCARevokeCert_RefusesANamedForeignTenant: a revoke that names another
// tenant is refused even for the caller's own certificate, which stays valid.
func TestXKMSCARevokeCert_RefusesANamedForeignTenant(t *testing.T) {
	registry := NewToolRegistry(newMinimalMockService(), newTestLogger(t))
	registry.SetCAService(xkmsca.New(testca.New(t, "mcp-ca-revoke"), "example.test"))
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	issued, err := registry.ExecuteTool(ctx, "xkms.ca.issueCert", map[string]interface{}{"profile": "client", "common_name": "bob", "validity_days": 1})
	require.NoError(t, err)
	serial := caResultField(t, issued, "serial_number")

	_, err = registry.ExecuteTool(ctx, "xkms.ca.revokeCert", map[string]interface{}{"serial_number": serial, "reason": 1, "tenant_id": "tenant-b"})
	require.Error(t, err)
	assert.Equal(t, toolErrorCodeOf(qberrors.ErrNotFound), toolErrorCode(err), "%v", err)
	is, err := registry.ExecuteTool(ctx, "xkms.ca.isRevoked", map[string]interface{}{"serial_number": serial})
	require.NoError(t, err)
	assert.Equal(t, false, caResultField(t, is, "revoked"))

	_, err = registry.ExecuteTool(ctx, "xkms.ca.revokeCert", map[string]interface{}{"serial_number": serial, "reason": 1, "tenant_id": "tenant-a"})
	require.NoError(t, err)
}

func mustMarshalResult(t *testing.T, v interface{}) interface{} {
	t.Helper()
	out, err := marshalResult(v)
	require.NoError(t, err)
	return out
}

func caResultField(t *testing.T, result interface{}, key string) interface{} {
	t.Helper()
	m, ok := result.(map[string]interface{})
	require.True(t, ok, "result is %T, want a JSON object", result)
	return m[key]
}

func newMCPTestCSR(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "alice"},
	}, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}
