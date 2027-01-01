//go:build !integration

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

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Fixtures
// =============================================================================

// tenantSecrets answers GetSecret from the secrets of the tenant in the
// context, the way the real secrets service scopes a read. It counts reads.
type tenantSecrets struct {
	SecretsService
	data  map[string]map[string][]byte
	reads int
}

func (s *tenantSecrets) GetSecret(ctx context.Context, req *GetSecretRequest) (*GetSecretResponse, error) {
	s.reads++
	tenantID, err := tenantctx.FromContext(ctx, "test.GetSecret")
	if err != nil {
		return nil, err
	}
	data, ok := s.data[tenantID][req.SecretID]
	if !ok {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "secrets.GetSecret"}
	}
	return &GetSecretResponse{Data: data}, nil
}

// twoTenantSecrets holds a secret named s3/id in tenant-1 and in tenant-2,
// each with its own value.
func twoTenantSecrets() *tenantSecrets {
	return &tenantSecrets{data: map[string]map[string][]byte{
		"tenant-1": {"s3/id": []byte("AKID-tenant-1"), "s3/secret": []byte("SK-tenant-1")},
		"tenant-2": {"s3/id": []byte("AKID-tenant-2")},
	}}
}

// asBackendAdmin binds an authenticated caller to a tenant context.
func asBackendAdmin(ctx context.Context) context.Context {
	return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "admin"})
}

// registerCall is one RegisterBackend call as the mock saw it.
type registerCall struct {
	settings     map[string]string
	openSettings map[string]string
	secretTenant string
	enabled      bool
}

// backendCalls records the registrations and unregistrations of a mock
// backend manager. fail makes the first registrations fail.
type backendCalls struct {
	registers   []registerCall
	unregisters int
	fail        int
}

// newBackendSecretsAdmin builds an admin service whose callers may read secrets.
func newBackendSecretsAdmin(t *testing.T, secrets SecretsService) (*objectStorageAdminService, *adminMockBackendManager, *backendCalls) {
	t.Helper()
	return newBackendSecretsAdminWith(t, backendSecrets{service: secrets, authz: &secretReadAuthz{}})
}

func newBackendSecretsAdminWith(t *testing.T, secrets backendSecrets) (*objectStorageAdminService, *adminMockBackendManager, *backendCalls) {
	t.Helper()
	backendMgr := newAdminMockBackendManager()
	svc, err := newObjectStorageAdminService(newAdminMockCatalogManager(), backendMgr, nil, newObjstoreMockLogger(), secrets)
	require.NoError(t, err)

	calls := &backendCalls{}
	backendMgr.registerBackendFn = func(name string, cfg *catalog.BackendConfig) error {
		calls.registers = append(calls.registers, registerCall{
			settings:     copyBackendSettings(cfg.Settings),
			openSettings: copyBackendSettings(cfg.OpenSettings),
			secretTenant: cfg.SecretTenant,
			enabled:      cfg.Enabled,
		})
		if calls.fail > 0 {
			calls.fail--
			return errors.New("store could not be opened")
		}
		backendMgr.AddBackend(name, nil, cfg.Clone())
		return nil
	}
	backendMgr.unregisterBackendFn = func(name string) error {
		calls.unregisters++
		backendMgr.mu.Lock()
		defer backendMgr.mu.Unlock()
		delete(backendMgr.backends, name)
		return nil
	}
	return svc.(*objectStorageAdminService), backendMgr, calls
}

// addTenant1Backend adds an s3 backend whose access key names tenant-1's s3/id.
func addTenant1Backend(backendMgr *adminMockBackendManager) {
	backendMgr.AddBackend("b1", nil, &catalog.BackendConfig{
		Type:         "s3",
		Enabled:      true,
		Tier:         catalog.TierHot,
		Settings:     map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"},
		SecretTenant: "tenant-1",
	})
}

// =============================================================================
// The settings check
// =============================================================================

func TestBackendSettings_Check(t *testing.T) {
	type tc struct {
		name, backendType, key, value string
		ok                            bool
	}
	var cases []tc
	for backendType, names := range backendSettingsByType {
		for _, setting := range names.settings {
			value := "value-" + setting
			if setting == "endpoint" {
				value = "https://storage.example.com:9000/path"
			}
			cases = append(cases, tc{backendType + "/" + setting, backendType, setting, value, true})
		}
		for _, credential := range names.credentials {
			ref := credential + backendSecretRefSuffix
			cases = append(cases,
				tc{backendType + "/" + ref, backendType, ref, "storage/" + credential, true},
				tc{backendType + "/plain " + credential, backendType, credential, "plain-" + credential + "-value", false},
			)
		}
	}
	cases = append(cases,
		tc{"s3/access_key", "s3", "access_key", "plain-access-1", false},
		tc{"s3/secret_key", "s3", "secret_key", "plain-2", false},
		tc{"azure/account_key", "azure", "account_key", "plain-account-3", false},
		tc{"azure/connection_string", "azure", "connection_string", "AccountKey=plain-4", false},
		tc{"local/s3 reference", "local", "accessKey_secret_ref", "s3/id", false},
		tc{"local/accessKey", "local", "accessKey", "plain-local-5", false},
		tc{"s3/endpoint with user information", "s3", "endpoint", "https://user:pw-6@s3.example.com", false},
		tc{"s3/endpoint with query", "s3", "endpoint", "https://s3.example.com/?X-Amz-Credential=pw-7", false},
		tc{"s3/empty reference", "s3", "accessKey_secret_ref", "", false},
		tc{"s3/tenant-prefixed reference", "s3", "secretKey_secret_ref", "tenant/x/y", false},
		tc{"s3/reference with a space", "s3", "accessKey_secret_ref", "a b", false},
		tc{"unknown type", "ftp", "host", "ftp.example.com", false},
	)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkBackendSettings(c.backendType, map[string]string{c.key: c.value}, false)
			if c.ok {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			requireQBCode(t, err, dberrors.ErrInvalidInput)
			assert.Contains(t, err.Error(), c.key)
			if c.value != "" {
				assert.NotContains(t, err.Error(), c.value)
			}
		})
	}

	t.Run("every setting of a type together", func(t *testing.T) {
		for backendType, names := range backendSettingsByType {
			settings := map[string]string{}
			for _, name := range names.accepted() {
				settings[name] = "a/b"
			}
			assert.NoError(t, checkBackendSettings(backendType, settings, false), backendType)
		}
	})

	t.Run("unknown type with no settings is left to the catalog", func(t *testing.T) {
		assert.NoError(t, checkBackendSettings("ftp", nil, false))
	})

	t.Run("minio is refused as an unknown type and the error names s3 with endpoint", func(t *testing.T) {
		settings := map[string]string{"bucket": "b", "endpoint": "https://storage.example.com:9000"}
		err := checkBackendSettings("minio", settings, false)
		require.Error(t, err)
		requireQBCode(t, err, dberrors.ErrInvalidInput)
		assert.Contains(t, err.Error(), `backend type "minio" is unknown`)
		assert.Contains(t, err.Error(), api.S3CompatibleHint)
	})

	t.Run("type is matched without case", func(t *testing.T) {
		assert.NoError(t, checkBackendSettings("S3", map[string]string{"bucket": "b"}, false))
	})

	t.Run("plain credential names the reference setting", func(t *testing.T) {
		err := checkBackendSettings("s3", map[string]string{"secretKey": "plain-8"}, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "secretKey_secret_ref")
	})

	t.Run("the first key in sorted order is reported", func(t *testing.T) {
		settings := map[string]string{"zeta": "1", "alpha": "2", "mid": "3"}
		for i := 0; i < 5; i++ {
			err := checkBackendSettings("s3", settings, false)
			require.Error(t, err)
			assert.Contains(t, err.Error(), `"alpha"`)
		}
	})
}

// =============================================================================
// Create and update
// =============================================================================

func TestCreateBackend_PlaintextCredentialRefused(t *testing.T) {
	svc, _, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
	ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))

	_, err := svc.CreateBackend(ctx, &CreateBackendRequest{
		Name:    "b1",
		Type:    BackendTypeS3,
		Tier:    StorageTierHot,
		Enabled: true,
		Config:  map[string]string{"bucket": "b", "accessKey": "AKIA-plain-create"},
	})
	require.Error(t, err)
	requireQBCode(t, err, dberrors.ErrInvalidInput)
	assert.NotContains(t, err.Error(), "AKIA-plain-create")
	assert.Empty(t, calls.registers)
	assert.Zero(t, calls.unregisters)
}

func TestUpdateBackend_PlaintextCredentialRefused(t *testing.T) {
	svc, backendMgr, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
	addTenant1Backend(backendMgr)
	ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))

	_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{
		Name:   "b1",
		Config: map[string]string{"secretKey": "SK-plain-update"},
	})
	require.Error(t, err)
	requireQBCode(t, err, dberrors.ErrInvalidInput)
	assert.NotContains(t, err.Error(), "SK-plain-update")
	assert.Empty(t, calls.registers)
	assert.Zero(t, calls.unregisters)
}

func TestCreateBackend_CredentialByReference(t *testing.T) {
	for _, tenant := range []struct {
		name     string
		ctx      context.Context
		tenantID string
	}{
		{"tenant", asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1")), "tenant-1"},
		{"system tenant", asBackendAdmin(tenantctx.WithSystem(context.Background())), tenantctx.SystemTenantID},
	} {
		t.Run(tenant.name, func(t *testing.T) {
			secrets := &tenantSecrets{data: map[string]map[string][]byte{
				tenant.tenantID: {"s3/id": []byte("AKID-1"), "s3/secret": []byte("SK-1")},
			}}
			svc, _, calls := newBackendSecretsAdmin(t, secrets)

			config := map[string]string{
				"bucket":               "b",
				"accessKey_secret_ref": "s3/id",
				"secretKey_secret_ref": "s3/secret",
			}
			_, err := svc.CreateBackend(tenant.ctx, &CreateBackendRequest{
				Name: "b1", Type: BackendTypeS3, Tier: StorageTierHot, Enabled: true, Config: config,
			})
			require.NoError(t, err)

			require.Len(t, calls.registers, 1)
			registered := calls.registers[0]
			assert.Equal(t, config, registered.settings)
			assert.Equal(t, map[string]string{"accessKey": "AKID-1", "secretKey": "SK-1"}, registered.openSettings)
			assert.Equal(t, tenant.tenantID, registered.secretTenant)
		})
	}

	t.Run("no reference records no tenant", func(t *testing.T) {
		svc, _, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
		ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))
		_, err := svc.CreateBackend(ctx, &CreateBackendRequest{
			Name: "b1", Type: BackendTypeS3, Tier: StorageTierHot, Config: map[string]string{"bucket": "b"},
		})
		require.NoError(t, err)
		require.Len(t, calls.registers, 1)
		assert.Empty(t, calls.registers[0].secretTenant)
		assert.Nil(t, calls.registers[0].openSettings)
	})
}

func TestCreateBackend_ReferenceErrors(t *testing.T) {
	create := func(t *testing.T, secrets SecretsService) (error, *backendCalls) {
		svc, _, calls := newBackendSecretsAdmin(t, secrets)
		ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))
		_, err := svc.CreateBackend(ctx, &CreateBackendRequest{
			Name: "b1", Type: BackendTypeS3, Tier: StorageTierHot,
			Config: map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"},
		})
		return err, calls
	}

	t.Run("missing secret", func(t *testing.T) {
		err, calls := create(t, &referenceSecrets{data: map[string][]byte{}})
		requireQBCode(t, err, dberrors.ErrInvalidInput)
		var notFound *dberrors.ReferenceNotFoundError
		require.ErrorAs(t, err, &notFound)
		assert.Equal(t, "accessKey_secret_ref", notFound.Field)
		assert.Empty(t, calls.registers)
	})

	t.Run("failing store", func(t *testing.T) {
		err, calls := create(t, &referenceSecrets{err: errReferenceStoreSealed})
		requireQBCode(t, err, dberrors.ErrUnavailable)
		var unavailable *dberrors.ReferenceUnavailableError
		require.ErrorAs(t, err, &unavailable)
		assert.Equal(t, "accessKey_secret_ref", unavailable.Field)
		assert.Empty(t, calls.registers)
	})

	t.Run("no secrets service", func(t *testing.T) {
		err, calls := create(t, nil)
		requireQBCode(t, err, dberrors.ErrUnavailable)
		var unavailable *dberrors.ReferenceUnavailableError
		require.ErrorAs(t, err, &unavailable)
		assert.Empty(t, calls.registers)
	})

	t.Run("empty secret", func(t *testing.T) {
		err, calls := create(t, &referenceSecrets{data: map[string][]byte{"s3/id": {}}})
		requireQBCode(t, err, dberrors.ErrInvalidInput)
		assert.Contains(t, err.Error(), "accessKey_secret_ref")
		assert.Empty(t, calls.registers)
	})
}

func TestUpdateBackend_MissingSecretKeepsTheBackend(t *testing.T) {
	svc, backendMgr, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
	addTenant1Backend(backendMgr)
	ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))

	_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{
		Name:   "b1",
		Config: map[string]string{"secretKey_secret_ref": "s3/missing"},
	})
	requireQBCode(t, err, dberrors.ErrInvalidInput)
	assert.Zero(t, calls.unregisters)
	assert.Empty(t, calls.registers)
	cfg, err := backendMgr.GetBackendConfig("b1")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"}, cfg.Settings)
}

func TestUpdateBackend_ReferenceReplacesThePlainSetting(t *testing.T) {
	svc, backendMgr, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
	// A backend from the server's configuration file holds a plain key.
	backendMgr.AddBackend("b1", nil, &catalog.BackendConfig{
		Type: "s3", Enabled: true, Tier: catalog.TierHot,
		Settings: map[string]string{"bucket": "b", "accessKey": "AKID-config-file"},
	})
	ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))

	_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{
		Name:   "b1",
		Config: map[string]string{"accessKey_secret_ref": "s3/id"},
	})
	require.NoError(t, err)
	require.Len(t, calls.registers, 1)
	assert.Equal(t, map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"}, calls.registers[0].settings)
	assert.Equal(t, map[string]string{"accessKey": "AKID-tenant-1"}, calls.registers[0].openSettings)
	assert.Equal(t, "tenant-1", calls.registers[0].secretTenant)
}

func TestUpdateBackend_AnotherTenantsReferenceRefused(t *testing.T) {
	svc, backendMgr, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
	addTenant1Backend(backendMgr)
	ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-2"))

	_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{
		Name:   "b1",
		Config: map[string]string{"region": "eu-west-1"},
	})
	requireQBCode(t, err, dberrors.ErrForbidden)
	assert.Zero(t, calls.unregisters)
	assert.Contains(t, backendMgr.ListBackends(), "b1")

	_, err = svc.UpdateBackend(ctx, &UpdateBackendRequest{Name: "b1", Tier: StorageTierWarm})
	require.NoError(t, err)
	assert.Empty(t, calls.registers, "a tier change must not reopen the store")
	cfg, err := backendMgr.GetBackendConfig("b1")
	require.NoError(t, err)
	assert.Equal(t, catalog.TierWarm, cfg.Tier)
	assert.Equal(t, "tenant-1", cfg.SecretTenant)
}

func TestSetBackendStatus_DisablesWithoutReadingSecrets(t *testing.T) {
	for name, secrets := range map[string]SecretsService{
		"the secret is gone":              &tenantSecrets{},
		"the secrets store cannot answer": &referenceSecrets{err: errReferenceStoreSealed},
		"no secrets service":              nil,
	} {
		t.Run(name, func(t *testing.T) {
			svc, backendMgr, calls := newBackendSecretsAdmin(t, secrets)
			addTenant1Backend(backendMgr)
			ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))

			_, err := svc.SetBackendStatus(ctx, &SetBackendStatusRequest{Name: "b1", Enabled: false})
			require.NoError(t, err)
			assert.Empty(t, calls.registers, "the store must not be opened again")
			cfg, err := backendMgr.GetBackendConfig("b1")
			require.NoError(t, err)
			assert.False(t, cfg.Enabled)
			assert.Equal(t, "tenant-1", cfg.SecretTenant)
		})
	}
}

func TestUpdateBackend_FailedReplacementKeepsThePrevious(t *testing.T) {
	svc, backendMgr, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
	addTenant1Backend(backendMgr)
	calls.fail = 1
	ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))

	_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{Name: "b1", Config: map[string]string{"region": "eu-west-1"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "re-register backend")

	require.Len(t, calls.registers, 1)
	assert.Zero(t, calls.unregisters)
	cfg, err := backendMgr.GetBackendConfig("b1")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"}, cfg.Settings)
	assert.True(t, cfg.Enabled)
}

// =============================================================================
// Who may name a secret
// =============================================================================

func TestBackendSecrets_CallerMustHoldSecretsRead(t *testing.T) {
	tenant1 := tenantctx.WithTenant(context.Background(), "tenant-1")
	denied := &qrdbsdk.PermissionDeniedError{Resource: "secrets", Action: "read", Subject: "admin"}
	failing := errors.New("role store sealed")

	callers := []struct {
		name  string
		ctx   context.Context
		authz qrdbsdk.Authorizer
		code  dberrors.ErrorCode
		cause error
	}{
		{"denied", asBackendAdmin(tenant1), &secretReadAuthz{err: denied}, dberrors.ErrForbidden, denied},
		{"denied by policy", asBackendAdmin(tenant1), &secretReadAuthz{err: &qrdbsdk.ABACPolicyDeniedError{}}, dberrors.ErrForbidden, nil},
		{"no identity", tenant1, &secretReadAuthz{}, dberrors.ErrForbidden, nil},
		{"failing authorizer", asBackendAdmin(tenant1), &secretReadAuthz{err: failing}, dberrors.ErrUnavailable, failing},
		{"no authorizer", asBackendAdmin(tenant1), nil, dberrors.ErrUnavailable, nil},
		{"no authorizer and no identity", tenant1, nil, dberrors.ErrUnavailable, nil},
	}
	operations := []struct {
		name string
		call func(context.Context, *objectStorageAdminService) error
	}{
		{"create", func(ctx context.Context, svc *objectStorageAdminService) error {
			_, err := svc.CreateBackend(ctx, &CreateBackendRequest{
				Name: "b2", Type: BackendTypeS3, Tier: StorageTierHot, Enabled: true,
				Config: map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"},
			})
			return err
		}},
		{"update of the endpoint alone", func(ctx context.Context, svc *objectStorageAdminService) error {
			_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{
				Name: "b1", Config: map[string]string{"endpoint": "https://elsewhere.example.com"},
			})
			return err
		}},
	}

	for _, operation := range operations {
		for _, caller := range callers {
			t.Run(operation.name+"/"+caller.name, func(t *testing.T) {
				secrets := twoTenantSecrets()
				svc, backendMgr, calls := newBackendSecretsAdminWith(t, backendSecrets{service: secrets, authz: caller.authz})
				addTenant1Backend(backendMgr)

				err := operation.call(caller.ctx, svc)
				requireQBCode(t, err, caller.code)
				if caller.cause != nil {
					require.ErrorIs(t, err, caller.cause)
				}
				var unavailable *dberrors.ReferenceUnavailableError
				if caller.code == dberrors.ErrUnavailable {
					require.ErrorAs(t, err, &unavailable)
					assert.Equal(t, "accessKey_secret_ref", unavailable.Field)
				} else {
					assert.False(t, errors.As(err, &unavailable), "a denial is not an outage")
				}

				assert.Zero(t, secrets.reads, "no secret may be read")
				assert.Empty(t, calls.registers)
				assert.Equal(t, []string{"b1"}, backendMgr.ListBackends())
				cfg, err := backendMgr.GetBackendConfig("b1")
				require.NoError(t, err)
				assert.Equal(t, map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"}, cfg.Settings)
			})
		}
	}

	t.Run("asked in the tenant that owns the secret", func(t *testing.T) {
		authz := &secretReadAuthz{}
		svc, backendMgr, calls := newBackendSecretsAdminWith(t, backendSecrets{service: twoTenantSecrets(), authz: authz})
		addTenant1Backend(backendMgr)
		require.NoError(t, operations[1].call(asBackendAdmin(tenant1), svc))
		assert.Equal(t, []string{"admin secrets:read in tenant-1"}, authz.asked)
		require.Len(t, calls.registers, 1)
	})

	t.Run("a system context needs no authorizer", func(t *testing.T) {
		svc, _, calls := newBackendSecretsAdminWith(t, backendSecrets{service: twoTenantSecrets()})
		require.NoError(t, operations[0].call(auth.NewSystemContext(tenant1), svc))
		require.Len(t, calls.registers, 1)
	})
}

// =============================================================================
// Replacing and migrating a backend
// =============================================================================

// A failed replacement, run on the catalog's own manager, leaves the store
// serving.
func TestUpdateBackend_FailedReplacementKeepsTheStoreUsable(t *testing.T) {
	backendMgr, err := catalog.NewBackendManager(nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = backendMgr.Close() })
	svc, err := newObjectStorageAdminService(newAdminMockCatalogManager(), backendMgr, nil, newObjstoreMockLogger(), backendSecrets{})
	require.NoError(t, err)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-1")

	dir := t.TempDir()
	_, err = svc.CreateBackend(ctx, &CreateBackendRequest{
		Name: "b1", Type: BackendTypeLocal, Tier: StorageTierHot, Enabled: true,
		Config: map[string]string{"path": filepath.Join(dir, "objects")},
	})
	require.NoError(t, err)
	before, err := backendMgr.GetBackend("b1")
	require.NoError(t, err)

	// A path below a regular file cannot be created.
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	_, err = svc.UpdateBackend(ctx, &UpdateBackendRequest{
		Name: "b1", Config: map[string]string{"path": filepath.Join(file, "objects")},
	})
	require.Error(t, err)

	after, err := backendMgr.GetBackend("b1")
	require.NoError(t, err)
	assert.Same(t, before, after)
	require.NoError(t, after.PutWithContext(ctx, "k", strings.NewReader("v")))
	cfg, err := backendMgr.GetBackendConfig("b1")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "objects"), cfg.Settings["path"])
}

func TestUpdateBackend_CloseFailureOfTheReplacedStoreIsNotAnError(t *testing.T) {
	svc, backendMgr, _ := newBackendSecretsAdmin(t, twoTenantSecrets())
	addTenant1Backend(backendMgr)
	register := backendMgr.registerBackendFn
	backendMgr.registerBackendFn = func(name string, cfg *catalog.BackendConfig) error {
		if err := register(name, cfg); err != nil {
			return err
		}
		return catalog.NewBackendCloseError(name, errors.New("close failed"))
	}
	ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))

	_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{Name: "b1", Config: map[string]string{"region": "eu-west-1"}})
	require.NoError(t, err)
	cfg, err := backendMgr.GetBackendConfig("b1")
	require.NoError(t, err)
	assert.Equal(t, "eu-west-1", cfg.Settings["region"])
}

func TestUpdateBackend_PartialCredentialMigrationRefused(t *testing.T) {
	secrets := twoTenantSecrets()
	svc, backendMgr, calls := newBackendSecretsAdmin(t, secrets)
	plain := map[string]string{"bucket": "b", "accessKey": "AKID-config-file", "secretKey": "SK-config-file"}
	backendMgr.AddBackend("b1", nil, &catalog.BackendConfig{
		Type: "s3", Enabled: true, Tier: catalog.TierHot, Settings: copyBackendSettings(plain),
	})
	ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))

	_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{
		Name: "b1", Tier: StorageTierWarm, Config: map[string]string{"accessKey_secret_ref": "s3/id"},
	})
	requireQBCode(t, err, dberrors.ErrInvalidInput)
	assert.Contains(t, err.Error(), `"secretKey_secret_ref"`)
	assert.NotContains(t, err.Error(), "SK-config-file")
	assert.Zero(t, secrets.reads)
	assert.Empty(t, calls.registers)
	cfg, err := backendMgr.GetBackendConfig("b1")
	require.NoError(t, err)
	assert.Equal(t, plain, cfg.Settings)
	assert.Equal(t, catalog.TierHot, cfg.Tier)

	refs := map[string]string{"accessKey_secret_ref": "s3/id", "secretKey_secret_ref": "s3/secret"}
	_, err = svc.UpdateBackend(ctx, &UpdateBackendRequest{Name: "b1", Config: refs})
	require.NoError(t, err)
	require.Len(t, calls.registers, 1)
	assert.Equal(t, map[string]string{
		"bucket": "b", "accessKey_secret_ref": "s3/id", "secretKey_secret_ref": "s3/secret",
	}, calls.registers[0].settings)
}

// =============================================================================
// Denied reads and removed references
// =============================================================================

func TestCreateBackend_DeniedSecretReadIsForbidden(t *testing.T) {
	for _, code := range []dberrors.ErrorCode{dberrors.ErrForbidden, dberrors.ErrCrossTenantAccess} {
		svc, _, calls := newBackendSecretsAdmin(t, &referenceSecrets{err: &dberrors.QBError{Code: code, Op: "secrets.GetSecret"}})
		ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))
		_, err := svc.CreateBackend(ctx, &CreateBackendRequest{
			Name: "b1", Type: BackendTypeS3, Tier: StorageTierHot,
			Config: map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"},
		})
		requireQBCode(t, err, code)
		assert.Contains(t, err.Error(), "accessKey_secret_ref")
		var unavailable *dberrors.ReferenceUnavailableError
		assert.False(t, errors.As(err, &unavailable), "a denial must not answer as an outage")
		assert.Empty(t, calls.registers)
	}
}

func TestBackend_EmptyReferenceRemovesItOnUpdateOnly(t *testing.T) {
	ctx := asBackendAdmin(tenantctx.WithTenant(context.Background(), "tenant-1"))

	t.Run("refused on create", func(t *testing.T) {
		svc, _, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
		_, err := svc.CreateBackend(ctx, &CreateBackendRequest{
			Name: "b1", Type: BackendTypeS3, Tier: StorageTierHot,
			Config: map[string]string{"bucket": "b", "accessKey_secret_ref": ""},
		})
		requireQBCode(t, err, dberrors.ErrInvalidInput)
		assert.Contains(t, err.Error(), "accessKey_secret_ref")
		assert.Empty(t, calls.registers)
	})

	t.Run("the tenant goes with the last reference", func(t *testing.T) {
		svc, backendMgr, _ := newBackendSecretsAdmin(t, twoTenantSecrets())
		backendMgr.AddBackend("b1", nil, &catalog.BackendConfig{
			Type: "s3", Enabled: true, Tier: catalog.TierHot, SecretTenant: "tenant-1",
			Settings: map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id", "secretKey_secret_ref": "s3/secret"},
		})

		_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{Name: "b1", Config: map[string]string{"secretKey_secret_ref": ""}})
		require.NoError(t, err)
		cfg, err := backendMgr.GetBackendConfig("b1")
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"}, cfg.Settings)
		assert.Equal(t, "tenant-1", cfg.SecretTenant)

		_, err = svc.UpdateBackend(ctx, &UpdateBackendRequest{Name: "b1", Config: map[string]string{"accessKey_secret_ref": ""}})
		require.NoError(t, err)
		cfg, err = backendMgr.GetBackendConfig("b1")
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"bucket": "b"}, cfg.Settings)
		assert.Empty(t, cfg.SecretTenant)
	})
}
