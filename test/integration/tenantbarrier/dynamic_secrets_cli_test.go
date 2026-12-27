//go:build integration

// Dynamic-secrets credential cases through the CLI on every transport
// (REST, gRPC, QUIC, MCP, Unix) against the seal-enabled node. A credential
// role needs the node's credential generator, which only a sealed node has,
// so these cases run here and not on the shared cluster. The same cases run
// over REST in dynamic_secrets_test.go.
//
// Each positive case first initializes its tenant's own barrier (strategy
// none, which leaves it initialized and unsealed) as the tenant admin of the
// runner's own session, and checks its status on every transport, so every
// generation runs against an initialized, unsealed tenant barrier.
//
// No assertion message or log line names a generated value: the generate
// and retrieve commands redact their stdout, and the messages name only IDs.
package tenantbarrier

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// cliGeneratedCredential matches the JSON tags of the SDK's
// dynamicsecrets.GenerateCredentialResponse, which `dynamic-secrets
// generate --output json` prints.
type cliGeneratedCredential struct {
	Credential *struct {
		CredentialID string            `json:"credential_id"`
		Data         map[string]string `json:"data"`
		LeaseID      string            `json:"lease_id"`
	} `json:"credential"`
	Lease *struct {
		LeaseID string `json:"lease_id"`
	} `json:"lease"`
	LeaseID string `json:"lease_id"`
}

// cliCredential is what a test keeps of one generated credential.
type cliCredential struct {
	ID        string
	LeaseID   string
	Value     string
	Reference string
}

// cliCreateRole creates a credential role through the CLI and deletes it
// when the test ends.
func cliCreateRole(t *testing.T, runner *cli.TestRunner, role string, config ...string) {
	t.Helper()
	runner.RunAndAssert(cli.DynamicSecretsRoleCreateCredentialCommand(role, config...))
	t.Cleanup(func() {
		_, _, _ = runner.Run(cli.DynamicSecretsRoleDeleteCommand(role))
	})
}

// cliInitializedBarriers records the tenants whose barrier cliTenantBarrier
// initialized: the transport subtests of one test share one tenant, and a
// barrier is initialized once, for the life of the test process, as it stays
// initialized on the node.
var cliInitializedBarriers = struct {
	sync.Mutex
	tenants map[string]bool
}{tenants: make(map[string]bool)}

// cliTenantBarrier initializes the barrier of the runner's tenant with the
// none strategy, once per tenant, as the tenant admin, with a bearer from the
// session the runner provisioned the tenant with, then checks on this
// transport that the barrier is initialized and unsealed with strategy none.
// Call it after the runner's first command, which provisions the tenant, and
// before the first generation.
func cliTenantBarrier(t *testing.T, runner *cli.TestRunner) {
	t.Helper()
	tenantID := runner.TenantAdminID()
	require.NotEmptyf(t, tenantID, "%s: the runner acts as a tenant admin", t.Name())

	ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
	defer cancel()
	bearer, err := runner.TenantAdminBearer(ctx)
	require.NoErrorf(t, err, "%s: tenant-admin bearer of tenant %s", t.Name(), tenantID)
	require.NotEmptyf(t, bearer, "%s: tenant-admin bearer of tenant %s is not empty", t.Name(), tenantID)

	func() {
		cliInitializedBarriers.Lock()
		defer cliInitializedBarriers.Unlock()
		if cliInitializedBarriers.tenants[tenantID] {
			return
		}
		initNoneBarrier(t, tenantID, bearer)
		// The entry is never removed: the barrier stays initialized on the
		// node after the transport subtest that initialized it ends, and the
		// next transport's subtest shares the tenant.
		cliInitializedBarriers.tenants[tenantID] = true
	}()

	assertBarrierStatus(t, ctx, tenantID, bearer, false, true, "none")
}

// cliGenerate generates a credential from role through the CLI and checks
// that it has an ID, a lease, a value and its credential:// reference.
func cliGenerate(t *testing.T, runner *cli.TestRunner, role string) cliCredential {
	t.Helper()
	stdout, stderr, err := runner.Run(cli.DynamicSecretsGenerateJSONCommand(role))
	require.NoErrorf(t, err, "%s: dynamic-secrets generate %s failed; stderr=%s", t.Name(), role, stderr)

	var resp cliGeneratedCredential
	require.NoErrorf(t, json.Unmarshal([]byte(strings.TrimSpace(stdout)), &resp),
		"%s: decode the generate response for role %s", t.Name(), role)
	require.NotNilf(t, resp.Credential, "%s: generate response for role %s has a credential", t.Name(), role)

	c := cliCredential{
		ID:        resp.Credential.CredentialID,
		LeaseID:   resp.LeaseID,
		Value:     resp.Credential.Data["value"],
		Reference: resp.Credential.Data["reference"],
	}
	if c.LeaseID == "" && resp.Lease != nil {
		c.LeaseID = resp.Lease.LeaseID
	}
	if c.LeaseID == "" {
		c.LeaseID = resp.Credential.LeaseID
	}
	require.NotEmptyf(t, c.ID, "%s: generated credential has an ID", t.Name())
	require.NotEmptyf(t, c.LeaseID, "%s: generated credential %s has a lease", t.Name(), c.ID)
	require.Equalf(t, credentialRefPfx+"dynamic-"+c.ID, c.Reference,
		"%s: reference names the stored credential %s", t.Name(), c.ID)
	require.Truef(t, c.Value != "", "%s: generated credential %s has a value", t.Name(), c.ID)
	return c
}

func TestDynamicSecretsCLI_CredentialGenerate(t *testing.T) {
	enabledCLITransports(t)
	cli.RunForAllTransportsAsTenantAdmin(t, "DynamicSecretsCLI_CredentialGenerate", "tb-dsc",
		func(t *testing.T, runner *cli.TestRunner) {
			role := cli.UniqueKey("dsc-gen")
			cliCreateRole(t, runner, role)
			cliTenantBarrier(t, runner)

			first := cliGenerate(t, runner, role)
			second := cliGenerate(t, runner, role)

			for i, c := range []cliCredential{first, second} {
				require.Falsef(t, strings.HasSuffix(c.Value, "="),
					"%s: credential %d (%s) value is unpadded", t.Name(), i, c.ID)
				raw, err := base64.RawURLEncoding.DecodeString(c.Value)
				require.Truef(t, err == nil, "%s: credential %d (%s) value is unpadded base64url", t.Name(), i, c.ID)
				require.Equalf(t, 32, len(raw),
					"%s: credential %d (%s) value decodes to the default 32 bytes", t.Name(), i, c.ID)
			}
			require.NotEqualf(t, first.ID, second.ID, "%s: each generation has its own ID", t.Name())
			require.Falsef(t, first.Value == second.Value, "%s: each generation has its own value", t.Name())
		})
}

func TestDynamicSecretsCLI_CredentialHexConfig(t *testing.T) {
	enabledCLITransports(t)
	cli.RunForAllTransportsAsTenantAdmin(t, "DynamicSecretsCLI_CredentialHexConfig", "tb-dsc",
		func(t *testing.T, runner *cli.TestRunner) {
			role := cli.UniqueKey("dsc-hex")
			cliCreateRole(t, runner, role, "length=48", "encoding=hex")
			cliTenantBarrier(t, runner)

			c := cliGenerate(t, runner, role)
			require.Equalf(t, 96, len(c.Value), "%s: 48 bytes of credential %s hex-encode to 96 characters", t.Name(), c.ID)
			_, err := hex.DecodeString(c.Value)
			require.Truef(t, err == nil, "%s: credential %s value is hex", t.Name(), c.ID)
		})
}

func TestDynamicSecretsCLI_CredentialLivesInStoreUntilRevoked(t *testing.T) {
	enabledCLITransports(t)
	cli.RunForAllTransportsAsTenantAdmin(t, "DynamicSecretsCLI_CredentialLivesInStoreUntilRevoked", "tb-dsc",
		func(t *testing.T, runner *cli.TestRunner) {
			role := cli.UniqueKey("dsc-store")
			cliCreateRole(t, runner, role)
			cliTenantBarrier(t, runner)

			c := cliGenerate(t, runner, role)
			name := "dynamic-" + c.ID

			stdout, stderr, err := runner.Run(cli.CredentialRetrieveRedactedCommand(name))
			require.NoErrorf(t, err, "%s: credential retrieve %s failed; stderr=%s", t.Name(), name, stderr)
			require.Truef(t, strings.Contains(stdout, c.Value),
				"%s: the credential store holds the generated value of %s", t.Name(), name)

			stdout, stderr, err = runner.Run(cli.DynamicSecretsLeaseListCommand())
			require.NoErrorf(t, err, "%s: lease list failed; stderr=%s", t.Name(), stderr)
			require.Containsf(t, stdout, c.LeaseID, "%s: lease list shows lease %s", t.Name(), c.LeaseID)

			runner.RunAndAssert(cli.DynamicSecretsLeaseRevokeCommand(c.LeaseID))

			notFound := regexp.MustCompile(`(?i)not found|does not exist`)
			deadline := time.Now().Add(15 * time.Second)
			for {
				stdout, stderr, err = runner.Run(cli.CredentialRetrieveRedactedCommand(name))
				if err != nil && notFound.MatchString(stdout+stderr) {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: credential %s not reported not-found 15s after lease %s was revoked; last err=%v stderr=%s",
						t.Name(), name, c.LeaseID, err, stderr)
				}
				time.Sleep(500 * time.Millisecond)
			}
		})
}

func TestDynamicSecretsCLI_CredentialRoleRejectsBadConfig(t *testing.T) {
	enabledCLITransports(t)
	cli.RunForAllTransportsAsTenantAdmin(t, "DynamicSecretsCLI_CredentialRoleRejectsBadConfig", "tb-dsc",
		func(t *testing.T, runner *cli.TestRunner) {
			for _, kv := range []string{"length=8", "colour=blue"} {
				cmd := cli.DynamicSecretsRoleCreateCredentialCommand(cli.UniqueKey("dsc-bad"), kv)
				cmd.ExpectSuccess = false
				cmd.ExpectError = []string{"credstore: "}
				runner.RunAndAssert(cmd)
			}
		})
}
