package processunit

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func spec(t *testing.T, p Policy) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	return raw
}

func TestEvaluator_ValidatesThePolicy(t *testing.T) {
	var ev policy.TenantEvaluator = Evaluator{}
	assert.Equal(t, policy.KindProcessUnit, ev.Kind())
	assert.Equal(t, policy.Kind("process-unit"), ev.Kind())
	require.NoError(t, ev.ValidateFor(tenantctx.SystemTenantID, spec(t, validPolicy())))

	t.Run("a policy that breaks a rule", func(t *testing.T) {
		p := validPolicy()
		p.Capabilities = []string{"ALL"}
		var fe *FieldError
		require.ErrorAs(t, ev.ValidateFor(tenantctx.SystemTenantID, spec(t, p)), &fe)
		assert.Equal(t, "policy.capabilities", fe.Field)
	})
	for name, raw := range map[string]string{
		"empty policy":   `{}`,
		"null":           `null`,
		"not JSON":       `{`,
		"unknown field":  `{"privileged":true}`,
		"trailing data":  string(spec(t, validPolicy())) + `{}`,
		"a wrong type":   `{"capabilities":"CHOWN"}`,
		"no policy data": ``,
	} {
		t.Run(name, func(t *testing.T) {
			err := ev.ValidateFor(tenantctx.SystemTenantID, json.RawMessage(raw))
			require.ErrorIs(t, err, ErrInvalidTemplate)
			_, err = ev.EvaluateFor(context.Background(), tenantctx.SystemTenantID, json.RawMessage(raw), validTemplate())
			require.ErrorIs(t, err, ErrInvalidTemplate, "an invalid policy decides nothing")
		})
	}
}

func TestEvaluator_OtherTenantRefused(t *testing.T) {
	ctx := context.Background()
	ev := Evaluator{}
	raw := spec(t, validPolicy())
	for _, tenant := range []string{"acme", "", "System", "system "} {
		t.Run("tenant "+tenant, func(t *testing.T) {
			err := ev.ValidateFor(tenant, raw)
			require.ErrorIs(t, err, ErrNotSystemTenant)
			var te *TenantError
			require.True(t, errors.As(err, &te))
			assert.Equal(t, tenant, te.Tenant)

			d, err := ev.EvaluateFor(ctx, tenant, raw, validTemplate())
			require.ErrorIs(t, err, ErrNotSystemTenant)
			assert.False(t, d.Allow)
		})
	}

	t.Run("no tenant", func(t *testing.T) {
		require.ErrorIs(t, ev.Validate(raw), ErrNotSystemTenant)
		d, err := ev.Evaluate(ctx, raw, validTemplate())
		require.ErrorIs(t, err, ErrNotSystemTenant)
		assert.False(t, d.Allow)
	})
}

func TestEvaluator_DecidesATemplate(t *testing.T) {
	ctx := context.Background()
	raw := spec(t, validPolicy())
	decide := func(input any) (policy.Decision, error) {
		return Evaluator{}.EvaluateFor(ctx, tenantctx.SystemTenantID, raw, input)
	}

	t.Run("within the policy", func(t *testing.T) {
		d, err := decide(validTemplate())
		require.NoError(t, err)
		assert.True(t, d.Allow)
		assert.Contains(t, d.Reason, validPolicy().Digest())
	})
	t.Run("asks for more than the policy", func(t *testing.T) {
		tpl := validTemplate()
		tpl.Security.Capabilities = []string{"SYS_ADMIN"}
		d, err := decide(tpl)
		require.NoError(t, err)
		assert.False(t, d.Allow)
		assert.Contains(t, d.Reason, "SYS_ADMIN")
	})
	t.Run("breaks a rule of the class", func(t *testing.T) {
		tpl := validTemplate()
		tpl.Image = "registry.example/app:1"
		d, err := decide(tpl)
		require.ErrorIs(t, err, ErrInvalidTemplate)
		assert.False(t, d.Allow)
	})
	for name, input := range map[string]any{"nil": nil, "nil template": (*Template)(nil), "another type": "template"} {
		t.Run("input "+name, func(t *testing.T) {
			d, err := decide(input)
			require.Error(t, err)
			assert.False(t, d.Allow)
		})
	}
}
