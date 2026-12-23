//go:build mcp

package mcp

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// namedTenantSecrets records the tenant each reached call runs in and the
// tenant a store request carries.
type namedTenantSecrets struct {
	service.SecretsService
	reached     []string
	storeTenant string
}

func (s *namedTenantSecrets) StoreSecret(ctx context.Context, req *service.StoreSecretRequest) (*service.StoreSecretResponse, error) {
	tenantID, _ := tenantctx.Lookup(ctx)
	s.reached = append(s.reached, tenantID)
	s.storeTenant = req.TenantID
	return &service.StoreSecretResponse{SecretID: "s1", Version: 1, Timestamp: time.Now()}, nil
}

func (s *namedTenantSecrets) GetSecret(ctx context.Context, _ *service.GetSecretRequest) (*service.GetSecretResponse, error) {
	tenantID, _ := tenantctx.Lookup(ctx)
	s.reached = append(s.reached, tenantID)
	return &service.GetSecretResponse{SecretID: "s1", Version: 1}, nil
}

// namedTenantService serves the recording secrets service.
type namedTenantService struct {
	*mockService
	secrets *namedTenantSecrets
}

func (s *namedTenantService) Secrets() service.SecretsService { return s.secrets }

// TestSecretsTools_NamedTenant checks quicbaas_secrets_store and
// quicbaas_secrets_get run in the caller's tenant when tenant_id names it or
// is omitted, and refuse any other tenant with an ErrForbidden error before
// the service is reached.
func TestSecretsTools_NamedTenant(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)

	cases := []struct {
		name    string
		caller  string
		named   string
		refused bool
	}{
		{name: "own tenant", caller: "tenant-a", named: "tenant-a"},
		{name: "no tenant named", caller: "tenant-a", named: ""},
		{name: "system names itself", caller: tenantctx.SystemTenantID, named: tenantctx.SystemTenantID},
		{name: "tenant names another", caller: "tenant-b", named: "tenant-a", refused: true},
		{name: "tenant names system", caller: "tenant-a", named: tenantctx.SystemTenantID, refused: true},
		{name: "system names a tenant", caller: tenantctx.SystemTenantID, named: "tenant-a", refused: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			secrets := &namedTenantSecrets{}
			registry := NewToolRegistry(&namedTenantService{mockService: &mockService{}, secrets: secrets}, log)
			ctx := tenantctx.WithTenant(context.Background(), tc.caller)

			store := map[string]interface{}{"name": "s1", "data": "dg=="}
			get := map[string]interface{}{"secret_id": "s1"}
			if tc.named != "" {
				store["tenant_id"] = tc.named
				get["tenant_id"] = tc.named
			}
			_, storeErr := registry.ExecuteTool(ctx, "quicbaas_secrets_store", store)
			_, getErr := registry.ExecuteTool(ctx, "quicbaas_secrets_get", get)

			if tc.refused {
				for _, err := range []error{storeErr, getErr} {
					var qbErr *errors.QBError
					require.True(t, stderrors.As(err, &qbErr), "err = %v", err)
					assert.Equal(t, errors.ErrForbidden, qbErr.Code)
				}
				assert.Empty(t, secrets.reached, "the service is not reached")
				return
			}
			require.NoError(t, storeErr)
			require.NoError(t, getErr)
			assert.Equal(t, []string{tc.caller, tc.caller}, secrets.reached)
			assert.Equal(t, tc.named, secrets.storeTenant)
		})
	}
}

// TestKVTools_NamedTenant checks the KV tools put, get, delete and list run
// in the caller's tenant when tenant_id names it, and refuse any other tenant
// with an ErrForbidden error before the store is reached, so a foreign
// target never writes, reads or deletes in the caller's namespace.
func TestKVTools_NamedTenant(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)

	for _, tc := range []struct {
		named   string
		refused bool
	}{{named: "tenant-a"}, {named: "tenant-b", refused: true}} {
		t.Run(tc.named, func(t *testing.T) {
			var reached []string
			record := func(ctx context.Context) {
				tenantID, _ := tenantctx.Lookup(ctx)
				reached = append(reached, tenantID)
			}
			svc := &mockService{
				putFunc: func(ctx context.Context, req *service.PutRequest) (*service.PutResponse, error) {
					record(ctx)
					return &service.PutResponse{ID: req.ID, Version: 1}, nil
				},
				getFunc: func(ctx context.Context, req *service.GetRequest) (*service.GetResponse, error) {
					record(ctx)
					return &service.GetResponse{ID: req.ID, Found: true, Data: []byte(`{}`)}, nil
				},
				deleteFunc: func(ctx context.Context, _ *service.DeleteRequest) (*service.DeleteResponse, error) {
					record(ctx)
					return &service.DeleteResponse{Deleted: true}, nil
				},
				listFunc: func(ctx context.Context, _ *service.ListRequest, out chan<- *service.ListResponse) error {
					record(ctx)
					close(out)
					return nil
				},
			}
			registry := NewToolRegistry(svc, log)
			ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

			calls := map[string]map[string]interface{}{
				"qrdb_put":    {"entity_type": "users", "id": 1, "data": map[string]interface{}{"v": 1}},
				"qrdb_get":    {"entity_type": "users", "id": 1},
				"qrdb_delete": {"entity_type": "users", "id": 1},
				"qrdb_list":   {"entity_type": "users"},
			}
			for tool, args := range calls {
				args["tenant_id"] = tc.named
				_, err := registry.ExecuteTool(ctx, tool, args)
				if tc.refused {
					var qbErr *errors.QBError
					require.True(t, stderrors.As(err, &qbErr), "%s: err = %v", tool, err)
					assert.Equal(t, errors.ErrForbidden, qbErr.Code, tool)
					continue
				}
				require.NoError(t, err, tool)
			}
			if tc.refused {
				assert.Empty(t, reached, "the store is not reached")
				return
			}
			assert.Equal(t, []string{"tenant-a", "tenant-a", "tenant-a", "tenant-a"}, reached)
		})
	}
}

// TestSecretsTools_EveryToolRefusesAForeignNamedTenant checks every secrets
// tool beyond store and get refuses a tenant_id naming another tenant, the
// system tenant's included, with an ErrForbidden error before the service is
// reached: the service embeds a nil SecretsService, so reaching it panics.
func TestSecretsTools_EveryToolRefusesAForeignNamedTenant(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)
	registry := NewToolRegistry(&namedTenantService{mockService: &mockService{}, secrets: &namedTenantSecrets{}}, log)

	tools := []string{
		"quicbaas_secrets_ensure", "quicbaas_secrets_list", "quicbaas_secrets_delete",
		"quicbaas_secrets_versions", "quicbaas_secrets_rollback", "quicbaas_secrets_rotate",
		"quicbaas_secrets_set_rotation_policy", "quicbaas_secrets_get_rotation_policy",
		"quicbaas_secrets_get_prefix", "quicbaas_secrets_watch", "quicbaas_secrets_update_status",
	}
	for _, pair := range [][2]string{{"tenant-b", "tenant-a"}, {"tenant-a", tenantctx.SystemTenantID}, {tenantctx.SystemTenantID, "tenant-a"}} {
		ctx := tenantctx.WithTenant(context.Background(), pair[0])
		for _, tool := range tools {
			args := map[string]interface{}{
				"tenant_id": pair[1], "name": "s1", "path": "s1", "secret_id": "s1",
				"prefix": "s", "version": 1, "status": "disabled", "data": "dg==",
			}
			var callErr error
			reached := func() (reached bool) {
				defer func() {
					if recover() != nil {
						reached = true
					}
				}()
				_, callErr = registry.ExecuteTool(ctx, tool, args)
				return false
			}()
			require.False(t, reached, "%s (caller %s, named %s) reached the service", tool, pair[0], pair[1])
			var qbErr *errors.QBError
			require.True(t, stderrors.As(callErr, &qbErr), "%s: err = %v", tool, callErr)
			assert.Equal(t, errors.ErrForbidden, qbErr.Code, tool)
		}
	}
}

// TestNamedTenantTools_MalformedTenantRefused checks a tenant_id that is
// present but not a string is refused as invalid input before the store is
// reached, on the KV and the secrets tools alike. Read as an empty tenant, it
// would have run the call in the caller's own tenant instead of refusing it.
func TestNamedTenantTools_MalformedTenantRefused(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)

	var reached int
	secrets := &namedTenantSecrets{}
	svc := &namedTenantService{mockService: &mockService{
		putFunc: func(context.Context, *service.PutRequest) (*service.PutResponse, error) {
			reached++
			return &service.PutResponse{ID: 1, Version: 1}, nil
		},
		deleteFunc: func(context.Context, *service.DeleteRequest) (*service.DeleteResponse, error) {
			reached++
			return &service.DeleteResponse{Deleted: true}, nil
		},
	}, secrets: secrets}
	registry := NewToolRegistry(svc, log)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	calls := map[string]map[string]interface{}{
		"qrdb_put":               {"entity_type": "users", "id": 1, "data": map[string]interface{}{"v": 1}},
		"qrdb_delete":            {"entity_type": "users", "id": 1},
		"quicbaas_secrets_store": {"name": "s1", "data": "dg=="},
		"quicbaas_secrets_get":   {"secret_id": "s1"},
	}
	for _, bad := range []interface{}{42, true, 1.5, []interface{}{"tenant-a"}} {
		for tool, base := range calls {
			args := map[string]interface{}{"tenant_id": bad}
			for k, v := range base {
				args[k] = v
			}
			_, err := registry.ExecuteTool(ctx, tool, args)
			var qbErr *errors.QBError
			require.True(t, stderrors.As(err, &qbErr), "%s tenant_id=%v: err = %v", tool, bad, err)
			assert.Equal(t, errors.ErrInvalidInput, qbErr.Code, "%s tenant_id=%v", tool, bad)
		}
	}
	assert.Zero(t, reached, "the KV store is not reached")
	assert.Empty(t, secrets.reached, "the secrets service is not reached")

	declared := 0
	for _, tool := range registry.tools {
		if !strings.HasPrefix(tool.Name, "quicbaas_secrets_") && !strings.HasPrefix(tool.Name, kvEntityToolPrefix) {
			continue
		}
		props, _ := tool.InputSchema["properties"].(map[string]interface{})
		prop, _ := props["tenant_id"].(map[string]interface{})
		assert.Equal(t, "string", prop["type"], "%s declares a string tenant_id", tool.Name)
		declared++
	}
	assert.NotZero(t, declared, "the KV and secrets tools are registered")
}
