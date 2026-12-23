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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Fixtures
// =============================================================================

// tenantSecrets answers GetSecret from the secrets of the tenant in the
// context, the way the real secrets service scopes a read.
type tenantSecrets struct {
	SecretsService
	data map[string]map[string][]byte
}

func (s *tenantSecrets) GetSecret(ctx context.Context, req *GetSecretRequest) (*GetSecretResponse, error) {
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

func newBackendSecretsAdmin(t *testing.T, secrets SecretsService) (*objectStorageAdminService, *adminMockBackendManager, *backendCalls) {
	t.Helper()
	backendMgr := newAdminMockBackendManager()
	var opts []ObjectStorageAdminOption
	if secrets != nil {
		opts = append(opts, WithBackendSecrets(secrets))
	}
	svc, err := NewObjectStorageAdminService(newAdminMockCatalogManager(), backendMgr, nil, newObjstoreMockLogger(), opts...)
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
		tc{"s3/secret_key", "s3", "secret_key", "plain-secret-2", false},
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
			err := checkBackendSettings(c.backendType, map[string]string{c.key: c.value})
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
			assert.NoError(t, checkBackendSettings(backendType, settings), backendType)
		}
	})

	t.Run("unknown type with no settings is left to the catalog", func(t *testing.T) {
		assert.NoError(t, checkBackendSettings("ftp", nil))
	})

	t.Run("type is matched without case", func(t *testing.T) {
		assert.NoError(t, checkBackendSettings("S3", map[string]string{"bucket": "b"}))
	})

	t.Run("plain credential names the reference setting", func(t *testing.T) {
		err := checkBackendSettings("s3", map[string]string{"secretKey": "plain-8"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "secretKey_secret_ref")
	})

	t.Run("the first key in sorted order is reported", func(t *testing.T) {
		settings := map[string]string{"zeta": "1", "alpha": "2", "mid": "3"}
		for i := 0; i < 5; i++ {
			err := checkBackendSettings("s3", settings)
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
	ctx := tenantctx.WithTenant(context.Background(), "tenant-1")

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
	ctx := tenantctx.WithTenant(context.Background(), "tenant-1")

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
		{"tenant", tenantctx.WithTenant(context.Background(), "tenant-1"), "tenant-1"},
		{"system tenant", tenantctx.WithSystem(context.Background()), tenantctx.SystemTenantID},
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
		ctx := tenantctx.WithTenant(context.Background(), "tenant-1")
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
		ctx := tenantctx.WithTenant(context.Background(), "tenant-1")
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
	ctx := tenantctx.WithTenant(context.Background(), "tenant-1")

	_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{
		Name:   "b1",
		Config: map[string]string{"secretKey_secret_ref": "s3/missing"},
	})
	requireQBCode(t, err, dberrors.ErrInvalidInput)
	assert.Zero(t, calls.unregisters)
	assert.Empty(t, calls.registers)
	assert.Contains(t, backendMgr.ListBackends(), "b1")
}

func TestUpdateBackend_ReferenceReplacesThePlainSetting(t *testing.T) {
	svc, backendMgr, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
	// A backend from the server's configuration file holds a plain key.
	backendMgr.AddBackend("b1", nil, &catalog.BackendConfig{
		Type: "s3", Enabled: true, Tier: catalog.TierHot,
		Settings: map[string]string{"bucket": "b", "accessKey": "AKID-config-file"},
	})
	ctx := tenantctx.WithTenant(context.Background(), "tenant-1")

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
	ctx := tenantctx.WithTenant(context.Background(), "tenant-2")

	_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{
		Name:   "b1",
		Config: map[string]string{"region": "eu-west-1"},
	})
	requireQBCode(t, err, dberrors.ErrForbidden)
	assert.Zero(t, calls.unregisters)
	assert.Contains(t, backendMgr.ListBackends(), "b1")

	_, err = svc.UpdateBackend(ctx, &UpdateBackendRequest{Name: "b1", Tier: StorageTierWarm})
	require.NoError(t, err)
	require.Len(t, calls.registers, 1)
	assert.Equal(t, map[string]string{"accessKey": "AKID-tenant-1"}, calls.registers[0].openSettings)
	assert.Equal(t, "tenant-1", calls.registers[0].secretTenant)
}

func TestSetBackendStatus_ResolvesReferencesAgain(t *testing.T) {
	svc, backendMgr, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
	addTenant1Backend(backendMgr)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-2")

	_, err := svc.SetBackendStatus(ctx, &SetBackendStatusRequest{Name: "b1", Enabled: false})
	require.NoError(t, err)
	require.Len(t, calls.registers, 1)
	assert.False(t, calls.registers[0].enabled)
	assert.Equal(t, map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"}, calls.registers[0].settings)
	assert.Equal(t, map[string]string{"accessKey": "AKID-tenant-1"}, calls.registers[0].openSettings)
	assert.Equal(t, "tenant-1", calls.registers[0].secretTenant)
}

func TestBackendReRegister_FailureRestoresThePrevious(t *testing.T) {
	previous := map[string]string{"bucket": "b", "accessKey_secret_ref": "s3/id"}

	for _, op := range []struct {
		name string
		call func(svc *objectStorageAdminService, ctx context.Context) error
	}{
		{"update", func(svc *objectStorageAdminService, ctx context.Context) error {
			_, err := svc.UpdateBackend(ctx, &UpdateBackendRequest{Name: "b1", Config: map[string]string{"region": "eu-west-1"}})
			return err
		}},
		{"status", func(svc *objectStorageAdminService, ctx context.Context) error {
			_, err := svc.SetBackendStatus(ctx, &SetBackendStatusRequest{Name: "b1", Enabled: false})
			return err
		}},
	} {
		t.Run(op.name, func(t *testing.T) {
			svc, backendMgr, calls := newBackendSecretsAdmin(t, twoTenantSecrets())
			addTenant1Backend(backendMgr)
			calls.fail = 1
			ctx := tenantctx.WithTenant(context.Background(), "tenant-1")

			err := op.call(svc, ctx)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "re-register backend")

			require.Len(t, calls.registers, 2)
			restored := calls.registers[1]
			assert.Equal(t, previous, restored.settings)
			assert.Equal(t, map[string]string{"accessKey": "AKID-tenant-1"}, restored.openSettings)
			assert.True(t, restored.enabled)
			assert.Contains(t, backendMgr.ListBackends(), "b1")
		})
	}
}
