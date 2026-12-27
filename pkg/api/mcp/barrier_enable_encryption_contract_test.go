//go:build mcp

package mcp

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBarrierEnableEncryptionSchemaMatchesExecutor pins one argument
// contract for the MCP enable-encryption tools (#1465): the schema each tool
// advertises and the executor behind it take the same names, go-qrdb's
// native `strategy` among them, and nothing the schema does not name. Each
// argument form the schema allows starts the migration through ExecuteTool;
// each form it forbids is refused.
func TestBarrierEnableEncryptionSchemaMatchesExecutor(t *testing.T) {
	wantProps := []string{
		"tenant_id", "strategy", "mechanism", "availability",
		"passphrase", "shamir_threshold", "shamir_total",
	}
	tools := []struct {
		name     string
		required []string
		// base holds the arguments the schema requires besides strategy.
		base     map[string]interface{}
		tenantID string
	}{
		{
			name:     "qrdb_barrier_enable_encryption",
			required: []string{"strategy"},
			base:     map[string]interface{}{},
		},
		{
			name:     "qrdb_tenant_barrier_enable_encryption",
			required: []string{"tenant_id", "strategy"},
			base:     map[string]interface{}{"tenant_id": "t1"},
			tenantID: "t1",
		},
	}

	with := func(base map[string]interface{}, kv ...interface{}) map[string]interface{} {
		out := map[string]interface{}{}
		for k, v := range base {
			out[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}

	for _, tool := range tools {
		t.Run(tool.name, func(t *testing.T) {
			fake := &fakeBarrierService{}
			r := newBarrierTestRegistry(t, fake)

			var schema map[string]interface{}
			for _, td := range r.ListTools() {
				if td.Name == tool.name {
					schema = td.InputSchema
				}
			}
			require.NotNilf(t, schema, "tool %q not registered", tool.name)

			props, ok := schema["properties"].(map[string]interface{})
			require.True(t, ok, "schema has no properties")
			got := make([]string, 0, len(props))
			for k := range props {
				got = append(got, k)
			}
			assert.ElementsMatch(t, wantProps, got,
				"the schema names go-qrdb's arguments and no alias")
			assert.ElementsMatch(t, tool.required, schema["required"])

			allowed := []struct {
				name string
				args map[string]interface{}
				want qrdbsdk.StrategyID
			}{
				{"strategy passphrase", with(tool.base, "strategy", "passphrase", "passphrase", "pw"), "passphrase"},
				{"strategy shamir", with(tool.base, "strategy", "shamir", "shamir_threshold", 2, "shamir_total", 3), "shamir"},
				{"every optional argument", with(tool.base,
					"strategy", "passphrase", "passphrase", "pw",
					"mechanism", string(qrdbsdk.MechanismInPlace),
					"availability", string(qrdbsdk.AvailabilityQuiesced)), "passphrase"},
			}
			for _, c := range allowed {
				t.Run("allows "+c.name, func(t *testing.T) {
					fake.gotEnableEncOpts = qrdbsdk.MigrationOptions{}
					fake.gotEnableEncTenantID = "unset"
					out, err := r.ExecuteTool(context.Background(), tool.name, c.args)
					require.NoError(t, err)
					assert.Equal(t, "migration_started", out.(map[string]interface{})["status"])
					assert.Equal(t, c.want, fake.gotEnableEncOpts.TargetStrategy)
					assert.Equal(t, tool.tenantID, fake.gotEnableEncTenantID)
				})
			}

			forbidden := []struct {
				name string
				args map[string]interface{}
			}{
				{"no strategy", with(tool.base, "passphrase", "pw")},
				{"target_strategy alone", with(tool.base, "target_strategy", "passphrase", "passphrase", "pw")},
				{"empty strategy", with(tool.base, "strategy", "", "target_strategy", "passphrase")},
			}
			for _, c := range forbidden {
				t.Run("refuses "+c.name, func(t *testing.T) {
					fake.gotEnableEncOpts = qrdbsdk.MigrationOptions{}
					_, err := r.ExecuteTool(context.Background(), tool.name, c.args)
					require.Error(t, err)
					assert.IsType(t, &BarrierTargetStrategyRequiredError{}, err)
					assert.Empty(t, fake.gotEnableEncOpts.TargetStrategy, "the service must not be called")
				})
			}

			refused := []struct {
				argument string
				value    string
				want     error
			}{
				{"mechanism", "copy", qrdbsdk.ErrMigrationInvalidMechanism},
				{"mechanism", "inplace", qrdbsdk.ErrMigrationInvalidMechanism},
				{"availability", "offline", qrdbsdk.ErrMigrationInvalidAvailability},
			}
			for _, c := range refused {
				t.Run("refuses "+c.argument+" "+c.value, func(t *testing.T) {
					fake.gotEnableEncOpts = qrdbsdk.MigrationOptions{}
					_, err := r.ExecuteTool(context.Background(), tool.name, with(tool.base,
						"strategy", "passphrase", "passphrase", "pw", c.argument, c.value))
					require.ErrorIs(t, err, c.want)
					assert.Empty(t, fake.gotEnableEncOpts.TargetStrategy, "no migration may start")
				})
			}
		})
	}
}
