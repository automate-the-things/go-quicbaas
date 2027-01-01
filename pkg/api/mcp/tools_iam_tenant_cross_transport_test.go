//go:build mcp && rest

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
)

// sharedTenantService serves the REST and embedded transports from the tenant
// manager the other transports use.
type sharedTenantService struct {
	*testutil.MockQuicBaaS
	tenants iam.TenantManager
}

func (s *sharedTenantService) GetTenantManager(context.Context) (iam.TenantManager, error) {
	return s.tenants, nil
}

// tenantTransport writes and reads the MFA requirement of the tenant "acme"
// through one transport.
type tenantTransport struct {
	name   string
	create func(ctx context.Context, required bool) error
	update func(ctx context.Context, required bool) error
	read   func(ctx context.Context) (bool, error)
}

// settingsMFARequired reads settings.mfa_required of a tenant answered as JSON.
func settingsMFARequired(body []byte) (bool, error) {
	var tenant struct {
		Settings *struct {
			MFARequired bool `json:"mfa_required"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(body, &tenant); err != nil {
		return false, err
	}
	if tenant.Settings == nil {
		return false, fmt.Errorf("the answer has no tenant settings: %s", body)
	}
	return tenant.Settings.MFARequired, nil
}

func mcpTenantTransport(tenants iam.TenantManager) tenantTransport {
	reg := newIAMTestRegistry(&mockIAMService{
		createTenantFunc: func(ctx context.Context, req *service.CreateTenantRequest) (*service.CreateTenantResponse, error) {
			tenant, err := tenants.CreateTenant(ctx, iam.CreateTenantOptions{ID: req.ID, Name: req.Name, Settings: req.Settings})
			if err != nil {
				return nil, err
			}
			return &service.CreateTenantResponse{Tenant: tenant, Timestamp: time.Now()}, nil
		},
		getTenantFunc: func(ctx context.Context, req *service.GetTenantRequest) (*service.GetTenantResponse, error) {
			tenant, err := tenants.GetTenant(ctx, req.ID)
			if err != nil {
				return nil, err
			}
			return &service.GetTenantResponse{Tenant: tenant, Timestamp: time.Now()}, nil
		},
		updateTenantFunc: tenants.UpdateTenant,
	})
	write := func(tool string) func(context.Context, bool) error {
		return func(ctx context.Context, required bool) error {
			_, err := reg.executeIAMTool(ctx, tool, map[string]interface{}{
				"id": "acme", "name": "Acme", "settings": map[string]interface{}{"mfa_required": required},
			})
			return err
		}
	}
	return tenantTransport{
		name:   "mcp",
		create: write("quicbaas_iam_tenant_create"),
		update: write("quicbaas_iam_tenant_update"),
		read: func(ctx context.Context) (bool, error) {
			result, err := reg.executeIAMTool(ctx, "quicbaas_iam_tenant_get", map[string]interface{}{"id": "acme"})
			if err != nil {
				return false, err
			}
			body, err := json.Marshal(result)
			if err != nil {
				return false, err
			}
			var answer struct {
				Tenant json.RawMessage `json:"tenant"`
			}
			if err := json.Unmarshal(body, &answer); err != nil {
				return false, err
			}
			return settingsMFARequired(answer.Tenant)
		},
	}
}

func restTenantTransport(t *testing.T, svc *sharedTenantService, log *logger.Logger) tenantTransport {
	t.Helper()
	cfg := rest.DefaultConfig()
	cfg.Address = ":0"
	server, err := rest.NewServer(svc, cfg, log)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	handler := rest.NewIAMHandler(rest.IAMHandlerDependencies{Server: server})

	send := func(ctx context.Context, serve http.HandlerFunc, method, body string, want int) ([]byte, error) {
		route := chi.NewRouteContext()
		route.URLParams.Add("tenant_id", "acme")
		req := httptest.NewRequest(method, "/api/v1/tenants/acme", strings.NewReader(body))
		req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, route))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		serve(w, req)
		if w.Code != want {
			return nil, fmt.Errorf("%s answered %d: %s", method, w.Code, w.Body)
		}
		return w.Body.Bytes(), nil
	}
	body := func(required bool) string {
		return fmt.Sprintf(`{"id":"acme","name":"Acme","settings":{"mfa_required":%t}}`, required)
	}
	return tenantTransport{
		name: "rest",
		create: func(ctx context.Context, required bool) error {
			_, err := send(ctx, handler.CreateTenant, http.MethodPost, body(required), http.StatusCreated)
			return err
		},
		update: func(ctx context.Context, required bool) error {
			_, err := send(ctx, handler.UpdateTenant, http.MethodPut, body(required), http.StatusOK)
			return err
		},
		read: func(ctx context.Context) (bool, error) {
			answer, err := send(ctx, handler.GetTenant, http.MethodGet, "", http.StatusOK)
			if err != nil {
				return false, err
			}
			return settingsMFARequired(answer)
		},
	}
}

func grpcTenantTransport(tenants iam.TenantManager, log *logger.Logger) tenantTransport {
	srv := grpc.NewIAMServer(grpc.NewIAMServiceAdapter(tenants, nil, nil, nil, nil, nil), log)
	return tenantTransport{
		name: "grpc",
		create: func(ctx context.Context, required bool) error {
			_, err := srv.CreateTenant(ctx, &iampb.CreateTenantRequest{
				Id: "acme", Name: "Acme", Settings: &iampb.TenantSettings{MfaRequired: proto.Bool(required)},
			})
			return err
		},
		update: func(ctx context.Context, required bool) error {
			_, err := srv.UpdateTenant(ctx, &iampb.UpdateTenantRequest{
				Id: "acme", Settings: &iampb.TenantSettings{MfaRequired: proto.Bool(required)},
			})
			return err
		},
		read: func(ctx context.Context) (bool, error) {
			tenant, err := srv.GetTenant(ctx, &iampb.GetTenantRequest{Id: "acme"})
			if err != nil {
				return false, err
			}
			return tenant.GetSettings().GetMfaRequired(), nil
		},
	}
}

func embeddedTenantTransport(t *testing.T, svc *sharedTenantService) tenantTransport {
	t.Helper()
	transport, err := embedded.New(svc)
	require.NoError(t, err)
	client := iamsdk.NewTenantClient(transport)
	settings := func(required bool) map[string]string {
		return map[string]string{"mfa_required": strconv.FormatBool(required)}
	}
	return tenantTransport{
		name: "embedded",
		create: func(ctx context.Context, required bool) error {
			_, err := client.Create(ctx, &iamsdk.CreateTenantRequest{ID: "acme", Name: "Acme", Settings: settings(required)})
			return err
		},
		update: func(ctx context.Context, required bool) error {
			_, err := client.Update(ctx, "acme", &iamsdk.UpdateTenantRequest{Settings: settings(required)})
			return err
		},
		read: func(ctx context.Context) (bool, error) {
			tenant, err := client.Get(ctx, "acme")
			if err != nil {
				return false, err
			}
			return strconv.ParseBool(tenant.Settings["mfa_required"])
		},
	}
}

// newTenantTransports returns every transport over one tenant store.
func newTenantTransports(t *testing.T) []tenantTransport {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	tenants := iam.NewDefaultTenantManager(iam.NewMemoryStorage())
	svc := &sharedTenantService{MockQuicBaaS: testutil.NewMockQuicBaaS(), tenants: tenants}
	return []tenantTransport{
		mcpTenantTransport(tenants),
		restTenantTransport(t, svc, log),
		grpcTenantTransport(tenants, log),
		embeddedTenantTransport(t, svc),
	}
}

// TestTenantMFARequirement_ReadsTheSameOnEveryTransport asserts that an MFA
// requirement created or changed through one transport is reported by each of
// the others.
func TestTenantMFARequirement_ReadsTheSameOnEveryTransport(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for i, name := range []string{"mcp", "rest", "grpc", "embedded"} {
		t.Run("written over "+name, func(t *testing.T) {
			transports := newTenantTransports(t)
			writer := transports[i]
			require.Equal(t, name, writer.name)

			assertAllRead := func(step string, want bool) {
				t.Helper()
				for _, reader := range transports {
					got, err := reader.read(ctx)
					require.NoError(t, err, "%s, read over %s", step, reader.name)
					assert.Equal(t, want, got, "%s, read over %s", step, reader.name)
				}
			}

			require.NoError(t, writer.create(ctx, true))
			assertAllRead("created with the requirement", true)
			require.NoError(t, writer.update(ctx, false))
			assertAllRead("requirement removed", false)
			require.NoError(t, writer.update(ctx, true))
			assertAllRead("requirement set again", true)
		})
	}
}
