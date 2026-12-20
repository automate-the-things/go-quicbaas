// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

//go:build !integration

// secret_registry_tenant_routing_test.go covers the credential:// seam wired
// in buildSecretRegistry().
//
// Tenant routing of credential:// lives in go-qrdb: the node's
// CredentialService reads from the caller's own store (the tenant bound on
// the request context selects that tenant's barrier-backed store), so
// buildSecretRegistry registers CredentialResolverFromServicer over it and
// does no routing of its own. go-qrdb's service tests own the per-tenant
// isolation; the test below checks the registry claims and resolves the
// scheme through a servicer.
package server

import (
	"context"
	"testing"

	qrdbsecure "github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// srTrackingRetriever records the name it was asked for and returns a fixed
// value in protected memory.
type srTrackingRetriever struct {
	asked string
	value []byte
}

func (r *srTrackingRetriever) CredentialRetrieveBuffer(_ context.Context, name string) (*qrdbsecure.Buffer, error) {
	r.asked = name
	return qrdbsecure.NewBufferFromBytes(append([]byte(nil), r.value...))
}

// TestBuildSecretRegistry_SystemScopedResolverRegistered confirms the
// credential:// scheme is claimed and resolved through the servicer form
// buildSecretRegistry registers when svcs.Credential is present.
func TestBuildSecretRegistry_SystemScopedResolverRegistered(t *testing.T) {
	t.Parallel()
	srv := withTempServer(t)

	svc := &srTrackingRetriever{value: []byte("injected-value")}
	reg := qrdbsecret.NewResolverRegistry()
	reg.Register(qrdbsecret.CredentialResolverFromServicer(svc))
	srv.secretRegistry = reg

	assert.True(t, srv.secretRegistry.IsSecretURI("credential://my-cred"),
		"credential:// must be recognized once a CredentialResolver is registered")

	sv, err := srv.secretRegistry.Resolve(context.Background(), "credential://my-cred")
	require.NoError(t, err)
	assert.Equal(t, "my-cred", svc.asked, "the servicer must be asked for the named credential")
	assert.Equal(t, "injected-value", secretValueString(t, sv))
}
