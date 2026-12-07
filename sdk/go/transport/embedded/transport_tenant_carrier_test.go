package embedded

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// tenantCarrier is one way an in-process caller carries its tenant.
type tenantCarrier struct {
	name string
	bind func(ctx context.Context, tenantID string) context.Context
}

var tenantCarriers = []tenantCarrier{
	{"tenant key", tenantctx.WithTenant},
	{"ContextWithTenant", transport.ContextWithTenant},
	{"subject", func(ctx context.Context, tenantID string) context.Context {
		return auth.SubjectIntoContext(ctx, interfaces.Subject{
			ID: "alice", Username: "alice", TenantID: tenantID, Authenticated: true,
		})
	}},
	{"qrdb identity", func(ctx context.Context, tenantID string) context.Context {
		return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "alice", TenantID: tenantID})
	}},
}

func newCarrierTestTransport(t *testing.T) (*Transport, *tenantWitnessAgentService) {
	t.Helper()
	witness := &tenantWitnessAgentService{
		fakeAgentService: &fakeAgentService{},
		log:              orchestration.NewMemorySessionEventLog(),
	}
	tr, err := New(&orchMock{
		mockQuicBaaS: &mockQuicBaaS{},
		agent:        witness,
		proj:         &fakeProjectService{},
		admin:        &fakeFleetAdminService{},
	})
	require.NoError(t, err)
	return tr, witness
}

func requireCarrierMismatch(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err, "a call whose tenant carriers disagree was accepted")
	var qbErr *sdkerrors.QBError
	require.True(t, errors.As(err, &qbErr), "want a QBError, got %T: %v", err, err)
	assert.Equal(t, sdkerrors.CodeForbidden, qbErr.Code)
	var mismatch *tenantctx.CarrierMismatchError
	assert.True(t, errors.As(err, &mismatch), "want a carrier mismatch refusal, got %v", err)
}

// TestEmbedded_TenantCarrierMismatchRefused: a call whose tenant carriers
// name different tenants is refused before any handler runs, for every pair
// of carriers, on a unary and a streaming method; carriers that agree reach
// the service bound to their tenant (go-quicbaas#3107).
func TestEmbedded_TenantCarrierMismatchRefused(t *testing.T) {
	for i, first := range tenantCarriers {
		for _, second := range tenantCarriers[i+1:] {
			pair := first.name + "+" + second.name
			cases := []struct {
				name         string
				firstTenant  string
				secondTenant string
				refused      bool
			}{
				{"disagree", "acme", "other", true},
				{"disagree with system", "acme", tenantctx.SystemTenantID, true},
				{"agree", "acme", "acme", false},
			}
			for _, c := range cases {
				ctx := func() context.Context {
					return second.bind(first.bind(context.Background(), c.firstTenant), c.secondTenant)
				}

				t.Run("Request/"+pair+"/"+c.name, func(t *testing.T) {
					tr, witness := newCarrierTestTransport(t)
					_, err := tr.Request(ctx(), "quicbaas.Orchestrator", "ListTasks", &orchestratorSDK.ListTasksRequest{})
					if c.refused {
						requireCarrierMismatch(t, err)
						assert.Empty(t, witness.seen, "a refused call reached the service")
						return
					}
					require.NoError(t, err)
					require.NotEmpty(t, witness.seen, "the service was never called")
					for i := range witness.seen {
						assert.Equal(t, "acme", witness.seen[i], "orchestration tenant, call %d", i)
					}
				})

				t.Run("RequestStream/"+pair+"/"+c.name, func(t *testing.T) {
					tr, _ := newCarrierTestTransport(t)
					s, err := tr.RequestStream(ctx(), "quicbaas.Orchestrator", "SubscribeJobEvents",
						&orchestratorSDK.SubscribeJobEventsRequest{JobID: "j1"})
					if c.refused {
						requireCarrierMismatch(t, err)
						assert.Nil(t, s, "a refused stream was opened")
						return
					}
					require.NoError(t, err)
					require.NotNil(t, s)
					_ = s.Close()
				})
			}
		}
	}
}

// TestEmbedded_SingleTenantCarrierUnchanged: a call that carries its tenant
// once binds that tenant, as before the carrier check.
func TestEmbedded_SingleTenantCarrierUnchanged(t *testing.T) {
	for _, carrier := range tenantCarriers {
		t.Run(carrier.name, func(t *testing.T) {
			tr, witness := newCarrierTestTransport(t)
			_, err := tr.Request(carrier.bind(context.Background(), "acme"), "quicbaas.Orchestrator", "ListTasks",
				&orchestratorSDK.ListTasksRequest{})
			require.NoError(t, err)
			require.NotEmpty(t, witness.seen, "the service was never called")
			assert.Equal(t, "acme", witness.seen[0])
		})
	}
}
