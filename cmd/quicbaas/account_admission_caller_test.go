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

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// admissionSessionsDirEnv names the directory
// TestAccountAdmissionSessionsHelperProcess writes its token files to.
const admissionSessionsDirEnv = "QUICBAAS_TEST_ADMISSION_SESSIONS_DIR"

// The tenant and the users the helper process makes, each user's home
// directory named after them. The demoted user lost the permission after the
// login, the promoted one gained it after the login.
const (
	admissionTenant   = "admissions-a"
	admissionOperator = "operator"
	admissionReader   = "reader"
	admissionDemoted  = "demoted"
	admissionPromoted = "promoted"
)

// admissionTokenPath is where the CLI stores the session of the user whose home
// directory is named after them in dir.
func admissionTokenPath(dir, user string) string {
	return filepath.Join(dir, user, ".quicbaas", "token")
}

// TestAccountAdmissionSessionsHelperProcess is not a test of its own: run as a
// child process with admissionSessionsDirEnv set, it boots the embedded CLI
// node over embeddedDataDirEnv, makes one tenant with its users, and writes a
// session token of each into the directory. The CLI has no login over the
// embedded transport, so the node's own OIDC provider issues them.
func TestAccountAdmissionSessionsHelperProcess(t *testing.T) {
	dir := os.Getenv(admissionSessionsDirEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	t.Cleanup(func() { assert.NoError(t, shutdownEmbeddedServer()) })
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	svc, err := getEmbeddedService()
	require.NoError(t, err)
	issuer, ok := svc.(interface {
		GetOIDCProvider(ctx context.Context) (*iam.OIDCProvider, error)
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
		IAM() service.IAMService
	})
	require.True(t, ok, "the service exposes its IAM and its OIDC provider")
	users := issuer.IAM()
	provider, err := issuer.GetOIDCProvider(ctx)
	require.NoError(t, err)
	identities, err := issuer.GetIdentityStore(ctx)
	require.NoError(t, err)

	_, err = users.CreateTenant(ctx, &service.CreateTenantRequest{ID: admissionTenant, Name: admissionTenant})
	require.NoError(t, err)
	const clearer, viewer = "clearer", "viewer"
	for name, permission := range map[string]string{clearer: "agent_accounts:delete", viewer: "agent_accounts:read"} {
		_, err := users.CreateRole(ctx, &service.IAMCreateRoleRequest{
			TenantID: admissionTenant, ID: name, Name: name, Permissions: []string{permission},
		})
		require.NoError(t, err)
	}
	ids := make(map[string]uint64)
	for user, role := range map[string]string{
		admissionOperator: clearer, admissionReader: viewer,
		admissionDemoted: clearer, admissionPromoted: viewer,
	} {
		created, err := users.CreateUser(ctx, &service.IAMCreateUserRequest{
			TenantID: admissionTenant, Email: user + "@example.com", Username: user, Name: user,
			Lifecycle: iam.LifecycleActive, Roles: []string{role},
		})
		require.NoError(t, err)
		ids[user] = created.User.ID
		token, expires, err := provider.IssueSessionToken(ctx, iam.SessionIdentity{
			Subject: user, UserID: created.User.ID, TenantID: admissionTenant, AuthMethod: "webauthn",
		})
		require.NoError(t, err)
		require.NoError(t, cli.SaveToken(admissionTokenPath(dir, user),
			&cli.TokenData{AccessToken: token, ExpiresAt: expires, TokenType: "Bearer"}))
	}
	require.NoError(t, identities.RevokeRole(ctx, admissionTenant, ids[admissionDemoted], clearer))
	require.NoError(t, identities.AssignRole(ctx, admissionTenant, ids[admissionPromoted], clearer))
}

// The two admission commands over the embedded transport run as the user whose
// session token the CLI has stored: a user with agent_accounts:delete lists, a
// user without it, another tenant's user, no token and a changed token are
// refused. The token's scopes and the user's current roles must both allow.
// Every invocation is its own process over one --data-dir.
func TestAccountAdmission_EmbeddedCLICaller(t *testing.T) {
	if testing.Short() {
		t.Skip("boots an embedded node in several child processes")
	}
	store, tokens := ownerOnlyDir(t), t.TempDir()
	helper := exec.Command(os.Args[0], "-test.run=^TestAccountAdmissionSessionsHelperProcess$")
	helper.Env = append(os.Environ(), admissionSessionsDirEnv+"="+tokens, embeddedDataDirEnv+"="+store)
	out, err := helper.CombinedOutput()
	require.NoError(t, err, "%s", out)

	operator, err := cli.LoadToken(admissionTokenPath(tokens, admissionOperator))
	require.NoError(t, err)
	// One character inside the signature, so that no claim is another one.
	changed := *operator
	at := strings.LastIndexByte(changed.AccessToken, '.') + 10
	replacement := "A"
	if changed.AccessToken[at] == 'A' {
		replacement = "B"
	}
	changed.AccessToken = changed.AccessToken[:at] + replacement + changed.AccessToken[at+1:]
	require.NoError(t, cli.SaveToken(admissionTokenPath(tokens, "changed"), &changed))

	run := func(t *testing.T, user, tenant string, verb ...string) (string, error) {
		t.Helper()
		t.Setenv("HOME", filepath.Join(tokens, user))
		args := append([]string{
			"--transport", "embedded", "--data-dir", store, "--tenant", tenant,
			"account", "admission",
		}, verb...)
		out, err := runCLIProcess(t, args...)
		for _, token := range []string{operator.AccessToken, changed.AccessToken} {
			require.False(t, strings.Contains(out, token), "the command prints a session token")
		}
		return out, err
	}

	t.Run("a user with the permission lists", func(t *testing.T) {
		out, err := run(t, admissionOperator, admissionTenant, "list", "--output", "json")
		require.NoError(t, err, out)
		start := strings.IndexByte(out, '{')
		require.GreaterOrEqual(t, start, 0, out)
		var page struct {
			Admissions []json.RawMessage `json:"admissions"`
		}
		require.NoError(t, json.NewDecoder(strings.NewReader(out[start:])).Decode(&page), out)
		assert.Empty(t, page.Admissions)
		assert.NotNil(t, page.Admissions, out)
	})
	t.Run("a user with the permission reaches the clear", func(t *testing.T) {
		out, err := run(t, admissionOperator, admissionTenant, "clear", "acct-1", "sess-1")
		require.Error(t, err, out)
		assert.Contains(t, out, "not found", "the store answers, not the caller check")
	})
	for name, tc := range map[string]struct{ user, tenant, want string }{
		"a user without the permission":   {admissionReader, admissionTenant, `required scope "agent_accounts:delete" not granted`},
		"a user demoted after the login":  {admissionDemoted, admissionTenant, "subject lacks agent_accounts:delete"},
		"a user promoted after the login": {admissionPromoted, admissionTenant, `required scope "agent_accounts:delete" not granted`},
		"a user of another tenant":        {admissionOperator, "system", "tenant"},
		"no token":                        {"missing", admissionTenant, "needs an authenticated operator"},
		"a changed token":                 {"changed", admissionTenant, "signature"},
	} {
		for _, verb := range [][]string{{"list"}, {"clear", "acct-1", "sess-1"}} {
			t.Run(fmt.Sprintf("%s is refused the %s", name, verb[0]), func(t *testing.T) {
				out, err := run(t, tc.user, tc.tenant, verb...)
				require.Error(t, err, out)
				assert.Contains(t, out, tc.want)
				assert.NotContains(t, out, "No orphaned admissions found")
			})
		}
	}
}
