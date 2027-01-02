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

// secret_registry_credential_test.go covers the credential:// resolver that
// buildSecretRegistry() registers over the node's credential service. go-qrdb
// routes every credential operation by the caller's tenant inside the service
// itself, so the registry wires the servicer directly.
package server

import (
	"context"
	"testing"

	qrdbsecure "github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubCredentialServicer answers CredentialRetrieveBuffer from a fixed map.
type stubCredentialServicer struct {
	values map[string]string
	names  []string
}

func (s *stubCredentialServicer) CredentialRetrieveBuffer(_ context.Context, name string) (*qrdbsecure.Buffer, error) {
	s.names = append(s.names, name)
	return qrdbsecure.NewBufferFromBytes([]byte(s.values[name]))
}

func TestBuildSecretRegistry_CredentialResolverFromServicer(t *testing.T) {
	t.Parallel()
	srv := withTempServer(t)

	svc := &stubCredentialServicer{values: map[string]string{"my-cred": "injected-value"}}
	reg := qrdbsecret.NewResolverRegistry()
	reg.Register(qrdbsecret.CredentialResolverFromServicer(svc))
	srv.secretRegistry = reg

	assert.True(t, srv.secretRegistry.IsSecretURI("credential://my-cred"),
		"credential:// must be recognized once a CredentialResolver is registered")

	ctx := context.Background()
	sv, err := srv.secretRegistry.Resolve(ctx, "credential://my-cred")
	require.NoError(t, err)
	defer sv.Clear()

	var got string
	require.NoError(t, sv.WithBytes(ctx, func(b []byte) error {
		got = string(b)
		return nil
	}))
	assert.Equal(t, "injected-value", got)
	assert.Equal(t, []string{"my-cred"}, svc.names)
}
