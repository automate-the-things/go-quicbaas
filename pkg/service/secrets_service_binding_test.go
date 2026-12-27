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

package service

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func requireBindingForbidden(t *testing.T, err error, msg ...any) {
	t.Helper()
	require.Error(t, err, msg...)
	var qe *errors.QBError
	require.True(t, stderrors.As(err, &qe), "want a QBError, got %v", err)
	require.Equal(t, errors.ErrForbidden, qe.Code, "%v", err)
}

// TestSecretsService_ServiceBindingGuardsTheServicesCredentials pins the
// secrets grant's binding: a service's services/<name>/ secrets are served
// to the workload its binding names and to in-process system calls, never to
// another principal of the tenant, and the plane's own keys are never
// writable by the workload.
func TestSecretsService_ServiceBindingGuardsTheServicesCredentials(t *testing.T) {
	t.Parallel()

	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	require.NoError(t, err)
	svc := newSecretsService(mgr, newMockLogger())

	base := tenantctx.WithSystem(context.Background())
	tenantID, err := secretsScopedTenant(base, "", "test")
	require.NoError(t, err)
	const web = "spiffe://example.org/tenant/acme/svc/web"
	seed := func(id string, meta map[string]string) {
		require.NoError(t, mgr.Store(base, secretsTenantScopedID(tenantID, id), map[string][]byte{"data": []byte("k-" + id)}, meta))
	}
	seed("services/web/binding", map[string]string{serviceBindingMeta: web})
	seed("services/web/svid", nil)
	seed("services/db/svid", nil) // no binding: the plane's keys stay refused
	seed("services/db/tls", nil)
	seed("app/config", nil)

	as := func(id string) context.Context {
		return auth.SubjectIntoContext(base, interfaces.Subject{ID: id, Authenticated: true})
	}

	t.Run("the bound workload reads its own credentials", func(t *testing.T) {
		got, err := svc.GetSecret(as(web), &GetSecretRequest{SecretID: "services/web/svid"})
		require.NoError(t, err)
		require.NotNil(t, got)
	})

	t.Run("another principal of the tenant is refused them", func(t *testing.T) {
		_, err := svc.GetSecret(as("mallory"), &GetSecretRequest{SecretID: "services/web/svid"})
		requireBindingForbidden(t, err)
		_, err = svc.GetSecret(as("spiffe://example.org/tenant/acme/svc/db"), &GetSecretRequest{SecretID: "services/web/svid"})
		requireBindingForbidden(t, err)
		_, err = svc.GetSecret(as(web), &GetSecretRequest{SecretID: "services/db/svid"})
		requireBindingForbidden(t, err, "a prefix with no binding keeps the plane's keys")
	})

	t.Run("an unbound prefix is the tenant's except the plane's keys", func(t *testing.T) {
		_, err := svc.StoreSecret(as("mallory"), &StoreSecretRequest{SecretID: "services/db/app-config", Name: "app-config", Data: []byte("x")})
		require.NoError(t, err, "a tenant writes ordinary data under an unbound prefix")
		got, err := svc.GetSecret(as("mallory"), &GetSecretRequest{SecretID: "services/db/app-config"})
		require.NoError(t, err)
		require.NotNil(t, got)
		listed, err := svc.GetSecretsByPrefix(as("mallory"), &GetSecretsByPrefixRequest{Prefix: "services/db/", IncludeData: true})
		require.NoError(t, err)
		var sawConfig bool
		for path := range listed.Secrets {
			if strings.HasSuffix(path, "services/db/app-config") {
				sawConfig = true
			}
			require.False(t, strings.HasSuffix(path, "/svid") || strings.HasSuffix(path, "/tls"), "the listing showed the plane's key %s", path)
		}
		require.True(t, sawConfig, "the listing shows the tenant's own secret: %v", listed.Secrets)

		for _, key := range []string{"svid", "tls", "binding"} {
			_, err = svc.GetSecret(as("mallory"), &GetSecretRequest{SecretID: "services/db/" + key})
			requireBindingForbidden(t, err, "read %s", key)
			_, err = svc.StoreSecret(as("mallory"), &StoreSecretRequest{SecretID: "services/db/" + key, Name: key, Data: []byte("x")})
			requireBindingForbidden(t, err, "write %s", key)
			_, err = svc.DeleteSecret(as("mallory"), &DeleteSecretRequest{SecretID: "services/db/" + key})
			requireBindingForbidden(t, err, "delete %s", key)
		}
		_, err = svc.GetSecret(as("mallory"), &GetSecretRequest{SecretID: "services/db/svid/extra"})
		requireBindingForbidden(t, err, "a path below a plane key is the plane's too")

		_, err = svc.DeleteSecret(as("mallory"), &DeleteSecretRequest{SecretID: "services/db/app-config"})
		require.NoError(t, err, "a tenant deletes its own data under an unbound prefix")
		_, err = svc.GetSecret(auth.NewSystemContext(base), &GetSecretRequest{SecretID: "services/db/app-config"})
		require.Error(t, err, "the delete removed it")
	})

	t.Run("a bound prefix stays the workload's", func(t *testing.T) {
		_, err := svc.StoreSecret(as(web), &StoreSecretRequest{SecretID: "services/web/app-token", Name: "app-token", Data: []byte("x")})
		require.NoError(t, err)
		_, err = svc.GetSecret(as("mallory"), &GetSecretRequest{SecretID: "services/web/app-token"})
		requireBindingForbidden(t, err)
		_, err = svc.StoreSecret(as("mallory"), &StoreSecretRequest{SecretID: "services/web/app-token", Name: "app-token", Data: []byte("y")})
		requireBindingForbidden(t, err)
		_, err = svc.DeleteSecret(as("mallory"), &DeleteSecretRequest{SecretID: "services/web/app-token"})
		requireBindingForbidden(t, err)
	})

	t.Run("a prefix listing hides another service's credentials", func(t *testing.T) {
		for _, prefix := range []string{"", "services/", "services/web/"} {
			got, err := svc.GetSecretsByPrefix(as("mallory"), &GetSecretsByPrefixRequest{Prefix: prefix, IncludeData: true})
			if err != nil {
				continue
			}
			for path := range got.Secrets {
				require.False(t, strings.Contains(path, "services/"), "prefix %q listed %s", prefix, path)
			}
		}
		got, err := svc.GetSecretsByPrefix(as(web), &GetSecretsByPrefixRequest{Prefix: "services/", IncludeData: true})
		require.NoError(t, err)
		for path := range got.Secrets {
			require.True(t, strings.Contains(path, "services/web/"), "the workload listed %s", path)
		}
		require.NotEmpty(t, got.Secrets)
	})

	t.Run("the workload never writes the plane's keys", func(t *testing.T) {
		_, err := svc.StoreSecret(as(web), &StoreSecretRequest{SecretID: "services/web/svid", Name: "svid", Data: []byte("x")})
		requireBindingForbidden(t, err)
		_, err = svc.StoreSecret(as(web), &StoreSecretRequest{SecretID: "services/web/binding", Name: "binding", Data: []byte("x")})
		requireBindingForbidden(t, err)
		_, err = svc.DeleteSecret(as("mallory"), &DeleteSecretRequest{SecretID: "services/web/svid"})
		requireBindingForbidden(t, err)
		_, err = svc.StoreSecret(as(web), &StoreSecretRequest{SecretID: "services/web/app-token", Name: "app-token", Data: []byte("x")})
		require.NoError(t, err, "the workload keeps its own secrets under its prefix")
	})

	t.Run("in-process system calls pass", func(t *testing.T) {
		_, err := svc.GetSecret(auth.NewSystemContext(base), &GetSecretRequest{SecretID: "services/db/svid"})
		require.NoError(t, err)
	})

	t.Run("other secrets are untouched", func(t *testing.T) {
		_, err := svc.GetSecret(as("mallory"), &GetSecretRequest{SecretID: "app/config"})
		require.NoError(t, err)
	})
}

// A network-authenticated system-tenant principal addresses every tenant's
// secrets by storage path; tenant/<t>/services/<name>/ is checked against
// tenant <t>'s binding exactly as a caller of <t> is.
func TestSecretsService_ServiceBindingCoversSystemTenantQualifiedIDs(t *testing.T) {
	t.Parallel()

	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	require.NoError(t, err)
	svc := newSecretsService(mgr, newMockLogger())

	system := tenantctx.WithSystem(context.Background())
	const web = "spiffe://example.org/tenant/acme/svc/web"
	seed := func(id string, meta map[string]string) {
		require.NoError(t, mgr.Store(system, secretsTenantScopedID("acme", id), map[string][]byte{"data": []byte("k-" + id)}, meta))
	}
	seed("services/web/binding", map[string]string{serviceBindingMeta: web})
	seed("services/web/tls", nil)
	const qualified = "tenant/acme/services/web/tls"

	operator := auth.SubjectIntoContext(system, interfaces.Subject{ID: "operator", Authenticated: true})
	require.False(t, auth.IsSystemContext(operator))

	t.Run("a system-tenant principal is refused the tenant's service credentials", func(t *testing.T) {
		_, err := svc.GetSecret(operator, &GetSecretRequest{SecretID: qualified})
		requireBindingForbidden(t, err)
		_, err = svc.GetSecret(operator, &GetSecretRequest{SecretID: "/" + qualified})
		requireBindingForbidden(t, err)
	})

	t.Run("a system-tenant listing hides them", func(t *testing.T) {
		for _, prefix := range []string{"", "tenant/", "tenant/acme/", "tenant/acme/services/"} {
			got, err := svc.ListSecrets(operator, &ListSecretsRequest{Prefix: prefix})
			if err != nil {
				continue
			}
			for _, s := range got.Secrets {
				require.False(t, strings.Contains(s.SecretID, "services/web/"), "prefix %q listed %s", prefix, s.SecretID)
			}
		}
	})

	t.Run("the bound workload of the tenant still reads them", func(t *testing.T) {
		acme := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "acme"), interfaces.Subject{ID: web, Authenticated: true})
		got, err := svc.GetSecret(acme, &GetSecretRequest{SecretID: "services/web/tls"})
		require.NoError(t, err)
		require.NotNil(t, got)
	})

	t.Run("an in-process system context still reads them", func(t *testing.T) {
		got, err := svc.GetSecret(auth.NewSystemContext(system), &GetSecretRequest{SecretID: qualified})
		require.NoError(t, err)
		require.NotNil(t, got)
	})
}
