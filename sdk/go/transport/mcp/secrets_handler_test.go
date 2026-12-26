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

package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// secretsTestValue is the secret of the replies in these tests; no error text
// may hold it, plain or in base64.
const secretsTestValue = "hunter2-top-secret"

var secretsTestTime = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// secretsReply is the text a secrets tool answers with for the service
// response v, less the keys in without.
func secretsReply(t *testing.T, v interface{}, without ...string) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	if len(without) == 0 {
		return string(raw)
	}
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &m))
	for _, key := range without {
		require.Contains(t, m, key)
		delete(m, key)
	}
	raw, err = json.Marshal(m)
	require.NoError(t, err)
	return string(raw)
}

// newSecretsTestClient returns a secrets client whose server has the one tool
// exp names. Store and Rotate carry a secret in their arguments, so the
// transport opts in to plain http.
func newSecretsTestClient(t *testing.T, exp mcpToolExpectation) secrets.Client {
	t.Helper()
	exp.opts = append(exp.opts, WithInsecurePlaintextCredentials())
	tr, cleanup := newFakeMCPServer(t, exp)
	t.Cleanup(cleanup)
	return secrets.NewClient(tr)
}

// secretsArgs asserts that a tool receives exactly want.
func secretsArgs(want map[string]interface{}) func(*testing.T, map[string]interface{}) {
	return func(t *testing.T, got map[string]interface{}) {
		if len(want) == 0 {
			assert.Empty(t, got)
			return
		}
		assert.Equal(t, want, got)
	}
}

func storeReply() *service.StoreSecretResponse {
	return &service.StoreSecretResponse{SecretID: "app/db", Version: 3, Timestamp: secretsTestTime}
}

func ensureReply() *service.EnsureSecretResponse {
	return &service.EnsureSecretResponse{SecretID: "app/db", Data: []byte(secretsTestValue),
		Generated: true, Version: 1, Timestamp: secretsTestTime}
}

func getReply(data string) *service.GetSecretResponse {
	return &service.GetSecretResponse{SecretID: "app/db", Version: 4, Data: []byte(data),
		Metadata: map[string]string{"CostCenter": "42"}, CreatedAt: secretsTestTime, Timestamp: secretsTestTime}
}

func TestSecretsStore_MCP(t *testing.T) {
	cases := []struct {
		name string
		req  *secrets.StoreSecretRequest
		want map[string]interface{}
	}{
		{"structured data", &secrets.StoreSecretRequest{Path: "app/db", Data: map[string]interface{}{"userName": "u"}},
			map[string]interface{}{"secret_id": "app/db", "name": "app/db", "data": b64(`{"userName":"u"}`)}},
		{"raw bytes and metadata", &secrets.StoreSecretRequest{Path: "app/db", Raw: []byte("\x00\xff not json"),
			Metadata: map[string]string{"CostCenter": "42", "a-b": "c"}},
			map[string]interface{}{"secret_id": "app/db", "name": "app/db", "data": b64("\x00\xff not json"),
				"metadata": map[string]interface{}{"CostCenter": "42", "a-b": "c"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_store",
				assertArgs: secretsArgs(c.want), rawText: secretsReply(t, storeReply())})
			resp, err := client.Store(context.Background(), c.req)
			require.NoError(t, err)
			assert.Equal(t, &secrets.StoreSecretResponse{Version: 3}, resp)
		})
	}
}

func TestSecretsEnsure_MCP(t *testing.T) {
	cases := []struct {
		name   string
		tenant string
		want   map[string]interface{}
	}{
		{"own tenant", "", map[string]interface{}{"path": "app/db", "length": float64(32), "encoding": "hex"}},
		{"named tenant", "t1", map[string]interface{}{"path": "app/db", "length": float64(32), "encoding": "hex",
			"tenant_id": "t1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_ensure",
				assertArgs: secretsArgs(c.want), rawText: secretsReply(t, ensureReply())})
			resp, err := client.Ensure(context.Background(), &secrets.EnsureSecretRequest{
				Path: "app/db", Length: 32, Encoding: "hex", TenantID: c.tenant})
			require.NoError(t, err)
			assert.Equal(t, &secrets.EnsureSecretResponse{Path: "app/db", Data: []byte(secretsTestValue),
				Generated: true, Version: 1}, resp)
		})
	}
}

func TestSecretsGet_MCP(t *testing.T) {
	latest := map[string]interface{}{"secret_id": "app/db"}
	cases := []struct {
		name string
		data string
		opts []secrets.GetOption
		args map[string]interface{}
		want map[string]interface{}
	}{
		{"JSON object", `{"userName":"u","n":1}`, nil, latest, map[string]interface{}{"userName": "u", "n": float64(1)}},
		{"plain text", "plain text", nil, latest, map[string]interface{}{"data": "plain text"}},
		{"JSON array", `[1]`, nil, latest, map[string]interface{}{"data": "[1]"}},
		{"JSON null", `null`, nil, latest, map[string]interface{}{"data": "null"}},
		{"no bytes", ``, nil, latest, map[string]interface{}{}},
		{"version", `{"a":"b"}`, []secrets.GetOption{secrets.WithVersion(4)},
			map[string]interface{}{"secret_id": "app/db", "version": float64(4)}, map[string]interface{}{"a": "b"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_get",
				assertArgs: secretsArgs(c.args), rawText: secretsReply(t, getReply(c.data))})
			resp, err := client.Get(context.Background(), "app/db", c.opts...)
			require.NoError(t, err)
			assert.Equal(t, &secrets.Secret{Path: "app/db", Data: c.want, Version: 4,
				Metadata: map[string]string{"CostCenter": "42"}, CreatedAt: secretsTestTime}, resp)
		})
	}

	t.Run("negative version is refused before any call", func(t *testing.T) {
		client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_get",
			assertArgs: refuseCall, rawText: secretsReply(t, getReply("x"))})
		_, err := client.Get(context.Background(), "app/db", secrets.WithVersion(-1))
		assert.Equal(t, errors.CodeInvalidInput, errors.Code(err))
	})
}

// refuseCall fails the test when the tool is called at all.
func refuseCall(t *testing.T, _ map[string]interface{}) { t.Error("the tool was called") }

func TestSecretsDelete_MCP(t *testing.T) {
	client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_delete",
		assertArgs: secretsArgs(map[string]interface{}{"secret_id": "app/db"}),
		rawText:    secretsReply(t, &service.DeleteSecretResponse{SecretID: "app/db", Deleted: true, Timestamp: secretsTestTime})})
	require.NoError(t, client.Delete(context.Background(), "app/db"))
}

// secretsPage is one reply of the list tool.
func secretsPage(next string, more bool, ids ...string) *service.ListSecretsResponse {
	page := &service.ListSecretsResponse{Secrets: []*service.Secret{}, NextCursor: next, HasMore: more, Timestamp: secretsTestTime}
	for _, id := range ids {
		page.Secrets = append(page.Secrets, &service.Secret{SecretID: id, Name: id, CurrentVersion: 1})
	}
	return page
}

// newSecretsPagesClient serves the list tool from pages, keyed by the cursor
// of the call, and records the arguments of each call.
func newSecretsPagesClient(t *testing.T, pages map[string]*service.ListSecretsResponse) (secrets.Client, *[]map[string]interface{}) {
	t.Helper()
	var calls []map[string]interface{}
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	srv.AddTool(mcpgo.NewTool("quicbaas_secrets_list"),
		func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			args := req.GetArguments()
			calls = append(calls, args)
			cursor, _ := args["cursor"].(string)
			page, ok := pages[cursor]
			if !ok || len(calls) > 10 {
				return mcpgo.NewToolResultError("unexpected page"), nil
			}
			return mcpgo.NewToolResultText(string(mustMarshalJSON(page))), nil
		})
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)
	tr, err := New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	return secrets.NewClient(tr), &calls
}

func TestSecretsList_MCP(t *testing.T) {
	threePages := map[string]*service.ListSecretsResponse{
		"":   secretsPage("c1", true, "app/b", "other/x"),
		"c1": secretsPage("c2", true, "app/a"),
		"c2": secretsPage("", false, "other/y", "app/c"),
	}

	t.Run("one page", func(t *testing.T) {
		client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_list",
			assertArgs: secretsArgs(nil), rawText: secretsReply(t, secretsPage("", false, "app/b", "app/a"))})
		resp, err := client.List(context.Background(), "")
		require.NoError(t, err)
		assert.Equal(t, &secrets.ListSecretsResponse{Paths: []string{"app/b", "app/a"}}, resp)
	})
	t.Run("every page in order", func(t *testing.T) {
		client, calls := newSecretsPagesClient(t, threePages)
		resp, err := client.List(context.Background(), "")
		require.NoError(t, err)
		assert.Equal(t, []string{"app/b", "other/x", "app/a", "other/y", "app/c"}, resp.Paths)
		require.Len(t, *calls, 3)
		assert.Empty(t, (*calls)[0])
		assert.Equal(t, map[string]interface{}{"cursor": "c1"}, (*calls)[1])
		assert.Equal(t, map[string]interface{}{"cursor": "c2"}, (*calls)[2])
	})
	t.Run("prefix against a server that ignores the filter", func(t *testing.T) {
		client, calls := newSecretsPagesClient(t, threePages)
		resp, err := client.List(context.Background(), "app/")
		require.NoError(t, err)
		assert.Equal(t, []string{"app/b", "app/a", "app/c"}, resp.Paths)
		require.Len(t, *calls, 3)
		filter := map[string]interface{}{"prefix": "app/"}
		assert.Equal(t, map[string]interface{}{"filter": filter}, (*calls)[0])
		assert.Equal(t, map[string]interface{}{"filter": filter, "cursor": "c1"}, (*calls)[1])
	})
	t.Run("repeated cursor", func(t *testing.T) {
		client, _ := newSecretsPagesClient(t, map[string]*service.ListSecretsResponse{
			"":   secretsPage("c1", true, "app/a"),
			"c1": secretsPage("c2", true, "app/b"),
			"c2": secretsPage("c1", true, "app/c"),
		})
		resp, err := client.List(context.Background(), "")
		assert.Nil(t, resp)
		assert.Equal(t, errors.CodeInternal, errors.Code(err))
	})
	t.Run("more without a cursor", func(t *testing.T) {
		client, _ := newSecretsPagesClient(t, map[string]*service.ListSecretsResponse{"": secretsPage("", true, "app/a")})
		resp, err := client.List(context.Background(), "")
		assert.Nil(t, resp)
		assert.Equal(t, errors.CodeInternal, errors.Code(err))
	})
	for name, text := range map[string]string{"null": `{"secrets":null,"has_more":false}`, "empty": `{"secrets":[],"has_more":false}`} {
		t.Run(name+" secrets", func(t *testing.T) {
			client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_list", rawText: text})
			resp, err := client.List(context.Background(), "")
			require.NoError(t, err)
			assert.Equal(t, []string{}, resp.Paths)
		})
	}
	for name, text := range map[string]string{"null entry": `{"secrets":[null]}`, "entry without an id": `{"secrets":[{"name":"x"}]}`} {
		t.Run(name, func(t *testing.T) {
			client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_list", rawText: text})
			_, err := client.List(context.Background(), "")
			assert.Equal(t, errors.CodeInternal, errors.Code(err))
		})
	}
}

// secretsVerbCase is one verb of the client with a valid reply of its tool.
type secretsVerbCase struct {
	verb  string
	tool  string
	reply interface{}
	// required are the reply keys whose absence is an error.
	required []string
	call     func(context.Context, secrets.Client) error
}

func secretsVerbCases() []secretsVerbCase {
	return []secretsVerbCase{
		{"Store", "quicbaas_secrets_store", storeReply(), []string{"secret_id", "version"},
			func(ctx context.Context, c secrets.Client) error {
				_, err := c.Store(ctx, &secrets.StoreSecretRequest{Path: "app/db", Raw: []byte(secretsTestValue)})
				return err
			}},
		{"Ensure", "quicbaas_secrets_ensure", ensureReply(), []string{"secret_id", "data"},
			func(ctx context.Context, c secrets.Client) error {
				_, err := c.Ensure(ctx, &secrets.EnsureSecretRequest{Path: "app/db", Length: 32, Encoding: "hex"})
				return err
			}},
		{"Get", "quicbaas_secrets_get", getReply(secretsTestValue), []string{"secret_id", "version"},
			func(ctx context.Context, c secrets.Client) error {
				_, err := c.Get(ctx, "app/db")
				return err
			}},
		{"List", "quicbaas_secrets_list", secretsPage("", false, "app/db"), []string{"secrets"},
			func(ctx context.Context, c secrets.Client) error {
				_, err := c.List(ctx, "")
				return err
			}},
		{"Delete", "quicbaas_secrets_delete", &service.DeleteSecretResponse{SecretID: "app/db", Deleted: true}, nil,
			func(ctx context.Context, c secrets.Client) error { return c.Delete(ctx, "app/db") }},
		{"Rotate", "quicbaas_secrets_rotate", rotateReply(), []string{"secret_id", "new_version"},
			func(ctx context.Context, c secrets.Client) error {
				_, err := c.Rotate(ctx, &secrets.RotateSecretRequest{SecretID: "app/db", NewData: []byte(secretsTestValue)})
				return err
			}},
		{"Rollback", "quicbaas_secrets_rollback", rollbackReply(), []string{"secret_id", "new_version"},
			func(ctx context.Context, c secrets.Client) error {
				_, err := c.Rollback(ctx, &secrets.RollbackSecretRequest{SecretID: "app/db", TargetVersion: 2})
				return err
			}},
		{"UpdateStatus", "quicbaas_secrets_update_status", statusReply(), []string{"secret_id"},
			func(ctx context.Context, c secrets.Client) error {
				return c.UpdateStatus(ctx, &secrets.UpdateSecretStatusRequest{SecretID: "app/db", Status: secrets.SecretStatusDisabled})
			}},
		{"SetRotationPolicy", "quicbaas_secrets_set_rotation_policy", setPolicyReply(), []string{"secret_id"},
			func(ctx context.Context, c secrets.Client) error {
				return c.SetRotationPolicy(ctx, &secrets.SetRotationPolicyRequest{SecretID: "app/db",
					Policy: &secrets.RotationPolicy{Enabled: true, Interval: 90 * time.Minute}})
			}},
		{"GetRotationPolicy", "quicbaas_secrets_get_rotation_policy", getPolicyReply(), []string{"secret_id"},
			func(ctx context.Context, c secrets.Client) error {
				_, err := c.GetRotationPolicy(ctx, "app/db")
				return err
			}},
	}
}

func rotateReply() *service.RotateSecretResponse {
	return &service.RotateSecretResponse{SecretID: "app/db", OldVersion: 3, NewVersion: 4, Timestamp: secretsTestTime}
}

func rollbackReply() *service.RollbackSecretResponse {
	return &service.RollbackSecretResponse{SecretID: "app/db", NewVersion: 5, Timestamp: secretsTestTime}
}

func statusReply() *service.UpdateSecretStatusResponse {
	return &service.UpdateSecretStatusResponse{SecretID: "app/db", OldStatus: service.SecretStatusEnabled,
		NewStatus: "disabled", Timestamp: secretsTestTime}
}

func servicePolicy() *service.SecretRotationPolicy {
	return &service.SecretRotationPolicy{Enabled: true, Interval: 90 * time.Minute, NextRotation: secretsTestTime,
		RetainVersions: 5, RotationLambda: "arn:fn"}
}

func setPolicyReply() *service.SetRotationPolicyResponse {
	return &service.SetRotationPolicyResponse{SecretID: "app/db", Policy: servicePolicy(), Timestamp: secretsTestTime}
}

func getPolicyReply() *service.GetRotationPolicyResponse {
	return &service.GetRotationPolicyResponse{SecretID: "app/db", Policy: servicePolicy(), Timestamp: secretsTestTime}
}

func TestSecretsRotate_MCP(t *testing.T) {
	cases := []struct {
		name     string
		metadata map[string]string
		want     map[string]interface{}
	}{
		{"value only", nil, map[string]interface{}{"secret_id": "app/db", "new_data": b64("\x00\xff")}},
		{"metadata", map[string]string{"CostCenter": "42", "a-b": "c"}, map[string]interface{}{"secret_id": "app/db",
			"new_data": b64("\x00\xff"), "metadata": map[string]interface{}{"CostCenter": "42", "a-b": "c"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_rotate",
				assertArgs: secretsArgs(c.want), rawText: secretsReply(t, rotateReply())})
			resp, err := client.Rotate(context.Background(), &secrets.RotateSecretRequest{
				SecretID: "app/db", NewData: []byte("\x00\xff"), Metadata: c.metadata})
			require.NoError(t, err)
			assert.Equal(t, &secrets.RotateSecretResponse{SecretID: "app/db", OldVersion: 3, NewVersion: 4}, resp)
		})
	}
}

func TestSecretsRollback_MCP(t *testing.T) {
	client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_rollback",
		assertArgs: secretsArgs(map[string]interface{}{"secret_id": "app/db", "target_version": float64(2)}),
		rawText:    secretsReply(t, rollbackReply())})
	resp, err := client.Rollback(context.Background(), &secrets.RollbackSecretRequest{SecretID: "app/db", TargetVersion: 2})
	require.NoError(t, err)
	assert.Equal(t, &secrets.RollbackSecretResponse{SecretID: "app/db", NewVersion: 5}, resp)
}

func TestSecretsUpdateStatus_MCP(t *testing.T) {
	client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_update_status",
		assertArgs: secretsArgs(map[string]interface{}{"secret_id": "app/db", "status": "disabled"}),
		rawText:    secretsReply(t, statusReply())})
	require.NoError(t, client.UpdateStatus(context.Background(),
		&secrets.UpdateSecretStatusRequest{SecretID: "app/db", Status: secrets.SecretStatusDisabled}))
}

func TestSecretsSetRotationPolicy_MCP(t *testing.T) {
	cases := []struct {
		name   string
		policy secrets.RotationPolicy
		want   map[string]interface{}
	}{
		{"every field", secrets.RotationPolicy{Enabled: true, Interval: 90 * time.Minute, RetainVersions: 5, RotationLambda: "arn:fn"},
			map[string]interface{}{"enabled": true, "interval": "1h30m0s", "retain_versions": float64(5), "rotation_lambda": "arn:fn"}},
		{"disabled", secrets.RotationPolicy{},
			map[string]interface{}{"enabled": false, "interval": "0s", "retain_versions": float64(0)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_set_rotation_policy",
				assertArgs: secretsArgs(map[string]interface{}{"secret_id": "app/db", "policy": c.want}),
				rawText:    secretsReply(t, setPolicyReply())})
			require.NoError(t, client.SetRotationPolicy(context.Background(),
				&secrets.SetRotationPolicyRequest{SecretID: "app/db", Policy: &c.policy}))
		})
	}

	t.Run("next rotation is refused before any call", func(t *testing.T) {
		client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_set_rotation_policy",
			assertArgs: refuseCall, rawText: secretsReply(t, setPolicyReply())})
		err := client.SetRotationPolicy(context.Background(), &secrets.SetRotationPolicyRequest{SecretID: "app/db",
			Policy: &secrets.RotationPolicy{Enabled: true, Interval: time.Hour, NextRotation: secretsTestTime}})
		require.Error(t, err)
		assert.Equal(t, errors.CodeInvalidInput, errors.Code(err))
		assert.Contains(t, err.Error(), "NextRotation")
	})
}

func TestSecretsGetRotationPolicy_MCP(t *testing.T) {
	args := secretsArgs(map[string]interface{}{"secret_id": "app/db"})
	t.Run("policy", func(t *testing.T) {
		client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_get_rotation_policy",
			assertArgs: args, rawText: secretsReply(t, getPolicyReply())})
		policy, err := client.GetRotationPolicy(context.Background(), "app/db")
		require.NoError(t, err)
		assert.Equal(t, &secrets.RotationPolicy{Enabled: true, Interval: 90 * time.Minute, NextRotation: secretsTestTime,
			RetainVersions: 5, RotationLambda: "arn:fn"}, policy)
	})
	t.Run("no policy", func(t *testing.T) {
		client := newSecretsTestClient(t, mcpToolExpectation{wantTool: "quicbaas_secrets_get_rotation_policy",
			assertArgs: args, rawText: secretsReply(t, &service.GetRotationPolicyResponse{SecretID: "app/db"})})
		_, err := client.GetRotationPolicy(context.Background(), "app/db")
		assert.Equal(t, errors.CodeNotFound, errors.Code(err))
	})
}

func TestSecretsTenantFromContext_MCP(t *testing.T) {
	for _, c := range secretsVerbCases() {
		for _, tenant := range []string{"tenant-a", ""} {
			t.Run(c.verb+" tenant "+tenant, func(t *testing.T) {
				client := newSecretsTestClient(t, mcpToolExpectation{wantTool: c.tool, rawText: secretsReply(t, c.reply),
					assertArgs: func(t *testing.T, args map[string]interface{}) {
						got, present := args["tenant_id"]
						assert.Equal(t, tenant != "", present)
						if tenant != "" {
							assert.Equal(t, tenant, got)
						}
					}})
				ctx := context.Background()
				if tenant != "" {
					ctx = transport.ContextWithTenant(ctx, tenant)
				}
				require.NoError(t, c.call(ctx, client))
			})
		}
	}
}

func TestSecretsMissingReplyKey_MCP(t *testing.T) {
	for _, c := range secretsVerbCases() {
		for _, key := range c.required {
			t.Run(c.verb+" without "+key, func(t *testing.T) {
				client := newSecretsTestClient(t, mcpToolExpectation{wantTool: c.tool, rawText: secretsReply(t, c.reply, key)})
				err := c.call(context.Background(), client)
				require.Error(t, err)
				assert.Equal(t, errors.CodeInternal, errors.Code(err))
				assert.Contains(t, err.Error(), "no "+key)
				assert.NotContains(t, err.Error(), secretsTestValue)
				assert.NotContains(t, err.Error(), b64(secretsTestValue))
			})
		}
	}
}

func TestSecretsToolError_MCP(t *testing.T) {
	for _, c := range secretsVerbCases() {
		t.Run(c.verb, func(t *testing.T) {
			client := newSecretsTestClient(t, mcpToolExpectation{wantTool: c.tool, rawText: "the tool refused", toolError: true})
			err := c.call(context.Background(), client)
			require.Error(t, err)
			assert.True(t, strings.Contains(err.Error(), "the tool refused"), "error = %v", err)
		})
	}
}

// TestSecretsStructWithoutField_MCP pins that a struct that lacks the field a
// verb reads is refused before any call.
func TestSecretsStructWithoutField_MCP(t *testing.T) {
	for _, c := range secretsVerbCases() {
		t.Run(c.verb, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: c.tool, assertArgs: refuseCall, rawText: "{}",
				opts: []Option{WithInsecurePlaintextCredentials()}})
			defer cleanup()
			_, err := tr.Request(context.Background(), "quicbaas.Secrets", c.verb, &struct{ Other string }{"x"})
			assert.Equal(t, errors.CodeInvalidInput, errors.Code(err))
		})
	}
}
