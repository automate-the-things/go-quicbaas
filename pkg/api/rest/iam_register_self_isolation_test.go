//go:build rest

package rest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// An anonymous begin never provisions a volume or raft tenant, even when a
// configuration that skipped the boot validator lists those modes: it is
// refused before anything is created.
func TestRegisterSelf_VolumeAndRaftRefusedBeforeProvisioning(t *testing.T) {
	for _, mode := range []string{config.TenantIsolationVolume, config.TenantIsolationRaft} {
		t.Run(mode, func(t *testing.T) {
			handler := setupSelfRegHandler(t, config.IAMSelfServiceRegistrationConfig{
				Enabled:               true,
				AllowedIsolationModes: []string{config.TenantIsolationKeyspace, mode},
				DefaultIsolationMode:  config.TenantIsolationKeyspace,
			})
			body, err := json.Marshal(SelfRegisterBeginRequest{
				TenantName: "Acme Inc", Email: "jane@acme.example", DisplayName: "Jane",
				IsolationMode: mode,
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register/begin", bytes.NewReader(body))
			w := httptest.NewRecorder()
			handler.RegisterSelfBegin(w, req)
			require.Equal(t, http.StatusBadRequest, w.Code, "begin body: %s", w.Body.String())
			require.Contains(t, w.Body.String(), ErrIsolationModeNotAllowed)

			tenants := handler.server.service.(*selfRegService).tenants
			require.Empty(t, tenants.lastCreateOpts.ID, "no tenant may be provisioned for a refused mode")
		})
	}
}

// The isolation mode a registrant chooses, among those the server allows, is
// the isolation type the engine tenant is provisioned with; an omitted mode
// provisions the configured default.
func TestRegisterSelf_IsolationModeReachesTheEngine(t *testing.T) {
	all := []string{
		config.TenantIsolationKeyspace, config.TenantIsolationBarrier,
		config.TenantIsolationVolume, config.TenantIsolationRaft,
	}
	cases := []struct {
		requested string
		def       string
		want      qrdbsdk.TenantIsolationType
	}{
		{requested: config.TenantIsolationKeyspace, want: qrdbsdk.TenantIsolationPrefix},
		{requested: config.TenantIsolationBarrier, want: qrdbsdk.TenantIsolationBarrier},
		{requested: "", def: config.TenantIsolationBarrier, want: qrdbsdk.TenantIsolationBarrier},
	}
	for _, tc := range cases {
		t.Run(tc.requested+"/"+tc.def, func(t *testing.T) {
			handler := setupSelfRegHandler(t, config.IAMSelfServiceRegistrationConfig{
				Enabled:               true,
				AllowedIsolationModes: all,
				DefaultIsolationMode:  tc.def,
			})
			body, err := json.Marshal(SelfRegisterBeginRequest{
				TenantName: "Acme Inc", Email: "jane@acme.example", DisplayName: "Jane",
				IsolationMode: tc.requested,
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register/begin", bytes.NewReader(body))
			w := httptest.NewRecorder()
			handler.RegisterSelfBegin(w, req)
			require.Equal(t, http.StatusOK, w.Code, "begin body: %s", w.Body.String())

			tenants := handler.server.service.(*selfRegService).tenants
			require.Equal(t, tc.want, tenants.lastCreateOpts.IsolationType,
				"the engine tenant must be provisioned with the accepted isolation mode")
		})
	}
}
