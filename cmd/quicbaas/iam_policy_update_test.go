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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

const updatePolicyYAML = `apiVersion: abac.quicbaas.automatethethings.com/v1
kind: Policy
metadata:
  name: update-policy
  tenant: tenant_update
  description: An updated policy
  priority: 7
  labels:
    team: platform
spec:
  rules:
    - name: allow-read
      effect: allow
      actions: [read]
`

// setupPolicyUpdate installs the IAM mock and a logger, keeps the policy
// flags to be restored, and writes content as the policy file.
func setupPolicyUpdate(t *testing.T, content string) (*testMockIAMClient, string) {
	t.Helper()
	// The command binds its flags to their defaults when it is built, so it
	// is built before the flags are set.
	policyUpdateCmd = newIAMPolicyUpdateCommand()
	mock, cleanup := setupIAMMock(t)
	t.Cleanup(cleanup)
	t.Cleanup(testInitLogger(t))
	origFile, origFormat := iamPolicyFile, iamOutputFormat
	t.Cleanup(func() { iamPolicyFile, iamOutputFormat = origFile, origFormat })

	path := filepath.Join(t.TempDir(), "policy.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	iamPolicyFile = path
	iamOutputFormat = "table"
	return mock, path
}

// policyUpdateCmd is the update command setupPolicyUpdate built.
var policyUpdateCmd = newIAMPolicyUpdateCommand()

// updatedPolicy answers an Update with a policy of two rules.
func updatedPolicy(_ context.Context, tenantID, name string, _ *iam.UpdatePolicyRequest) (*iam.Policy, error) {
	return &iam.Policy{Name: name, TenantID: tenantID, Rules: []iam.Rule{{Name: "a"}, {Name: "b"}}}, nil
}

func TestIAMPolicyUpdate_TableOutput(t *testing.T) {
	mock, _ := setupPolicyUpdate(t, updatePolicyYAML)
	mock.policyClient.UpdateFunc = updatedPolicy

	var err error
	out := captureStdoutOutput(func() { err = runIAMPolicyUpdateCommand(policyUpdateCmd, nil) })
	require.NoError(t, err)
	assert.Contains(t, out, "Policy updated successfully:")
	assert.Contains(t, out, "Name: update-policy")
	assert.Contains(t, out, "Tenant: tenant_update")
	assert.Contains(t, out, "Rules: 2")
}

func TestIAMPolicyUpdate_JSONOutput(t *testing.T) {
	mock, _ := setupPolicyUpdate(t, updatePolicyYAML)
	mock.policyClient.UpdateFunc = updatedPolicy
	iamOutputFormat = "json"

	var err error
	out := captureStdoutOutput(func() { err = runIAMPolicyUpdateCommand(policyUpdateCmd, nil) })
	require.NoError(t, err)
	var got iam.Policy
	require.NoError(t, json.Unmarshal([]byte(out), &got), "output: %s", out)
	assert.Equal(t, "update-policy", got.Name)
	assert.Equal(t, "tenant_update", got.TenantID)
	assert.Len(t, got.Rules, 2)
}

func TestIAMPolicyUpdate_RequestCarriesTenantNameAndYAML(t *testing.T) {
	mock, _ := setupPolicyUpdate(t, updatePolicyYAML)
	var gotTenant, gotName string
	var gotReq *iam.UpdatePolicyRequest
	mock.policyClient.UpdateFunc = func(ctx context.Context, tenantID, name string, req *iam.UpdatePolicyRequest) (*iam.Policy, error) {
		gotTenant, gotName, gotReq = tenantID, name, req
		return updatedPolicy(ctx, tenantID, name, req)
	}

	var err error
	captureStdoutOutput(func() { err = runIAMPolicyUpdateCommand(policyUpdateCmd, nil) })
	require.NoError(t, err)
	assert.Equal(t, "tenant_update", gotTenant)
	assert.Equal(t, "update-policy", gotName)
	require.NotNil(t, gotReq)
	assert.Equal(t, updatePolicyYAML, string(gotReq.SpecYAML))
	require.NotNil(t, gotReq.Description)
	assert.Equal(t, "An updated policy", *gotReq.Description)
	require.NotNil(t, gotReq.Priority)
	assert.Equal(t, 7, *gotReq.Priority)
	assert.Equal(t, map[string]string{"team": "platform"}, gotReq.Labels)
}

func TestIAMPolicyUpdate_MissingFile(t *testing.T) {
	setupPolicyUpdate(t, updatePolicyYAML)
	iamPolicyFile = filepath.Join(t.TempDir(), "missing.yaml")

	err := runIAMPolicyUpdateCommand(policyUpdateCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read policy file")
}

func TestIAMPolicyUpdate_MalformedYAML(t *testing.T) {
	setupPolicyUpdate(t, "{{not yaml")

	err := runIAMPolicyUpdateCommand(policyUpdateCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse policy YAML")
}

func TestIAMPolicyUpdate_RefusesAnIncompleteDocument(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"no metadata":  {"kind: Policy\n", "policy must have metadata section"},
		"no name":      {"metadata:\n  tenant: tenant_update\n", "policy must have metadata.name"},
		"no tenant":    {"metadata:\n  name: update-policy\n", "policy must have metadata.tenant"},
		"bad priority": {"metadata:\n  name: update-policy\n  tenant: tenant_update\n  priority: high\n", "metadata.priority must be an integer"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			mock, _ := setupPolicyUpdate(t, tc.yaml)
			called := false
			mock.policyClient.UpdateFunc = func(ctx context.Context, tenantID, n string, req *iam.UpdatePolicyRequest) (*iam.Policy, error) {
				called = true
				return updatedPolicy(ctx, tenantID, n, req)
			}

			err := runIAMPolicyUpdateCommand(policyUpdateCmd, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.False(t, called, "an incomplete document must not reach the client")
		})
	}
}

func TestIAMPolicyUpdate_ClientFactoryError(t *testing.T) {
	setupPolicyUpdate(t, updatePolicyYAML)
	iamClientFactory = func() (iam.Client, error) {
		return nil, errors.New(errors.ErrUnavailable, "test", "connection failed")
	}

	err := runIAMPolicyUpdateCommand(policyUpdateCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection failed")
}

func TestIAMPolicyUpdate_UpdateError(t *testing.T) {
	mock, _ := setupPolicyUpdate(t, updatePolicyYAML)
	mock.policyClient.UpdateFunc = func(context.Context, string, string, *iam.UpdatePolicyRequest) (*iam.Policy, error) {
		return nil, errors.New(errors.ErrNotFound, "test", "policy update-policy not found")
	}

	err := runIAMPolicyUpdateCommand(policyUpdateCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestIAMPolicyUpdate_BadOutputFormat(t *testing.T) {
	mock, _ := setupPolicyUpdate(t, updatePolicyYAML)
	called := false
	mock.policyClient.UpdateFunc = func(ctx context.Context, tenantID, n string, req *iam.UpdatePolicyRequest) (*iam.Policy, error) {
		called = true
		return updatedPolicy(ctx, tenantID, n, req)
	}
	iamOutputFormat = "no-such-format"

	var err error
	out := captureStdoutOutput(func() { err = runIAMPolicyUpdateCommand(policyUpdateCmd, nil) })
	require.Error(t, err)
	assert.Empty(t, out)
	assert.False(t, called, "a bad output format must be refused before the update")
}

// TestBuildPolicyUpdateRequest_CarriesMetadata: the servers read a
// policy's description, labels and priority from the update request's
// fields, so a file's metadata must reach those fields as well as the spec.
func TestBuildPolicyUpdateRequest_CarriesMetadata(t *testing.T) {
	raw := []byte(`apiVersion: abac.quicbaas.automatethethings.com/v1
kind: Policy
metadata:
  name: p1
  tenant: t1
  description: second
  priority: 7
  labels:
    tier: gold
spec:
  rules:
    - name: r
      effect: allow
      actions: [read]
      resources: [keys/**]
`)
	var doc map[string]interface{}
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	req, err := buildPolicyUpdateRequest(doc["metadata"].(map[string]interface{}), raw)
	require.NoError(t, err)
	require.NotNil(t, req.Description)
	assert.Equal(t, "second", *req.Description)
	require.NotNil(t, req.Priority)
	assert.Equal(t, 7, *req.Priority)
	assert.Equal(t, map[string]string{"tier": "gold"}, req.Labels)
	assert.Equal(t, raw, req.SpecYAML)
	assert.Nil(t, req.Enabled)
	assert.Nil(t, req.Effect)
}

// TestBuildPolicyUpdateRequest_UnsetMetadataLeftUnset: metadata the file
// does not set is not sent, so the stored value stays.
func TestBuildPolicyUpdateRequest_UnsetMetadataLeftUnset(t *testing.T) {
	req, err := buildPolicyUpdateRequest(map[string]interface{}{"name": "p1", "tenant": "t1"}, []byte("x"))
	require.NoError(t, err)
	assert.Nil(t, req.Description)
	assert.Nil(t, req.Priority)
	assert.Nil(t, req.Labels)
}

// TestBuildPolicyUpdateRequest_RefusesBadMetadata: a priority or label of
// the wrong type is refused rather than dropped.
func TestBuildPolicyUpdateRequest_RefusesBadMetadata(t *testing.T) {
	for name, md := range map[string]map[string]interface{}{
		"priority": {"priority": "high"},
		"labels":   {"labels": []interface{}{"a"}},
		"label":    {"labels": map[string]interface{}{"a": 1}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := buildPolicyUpdateRequest(md, nil)
			require.Error(t, err)
		})
	}
}

// TestIAMPolicyCommand_HasUpdate: the policy command offers update.
func TestIAMPolicyCommand_HasUpdate(t *testing.T) {
	cmd, _, err := newIAMPolicyCommand().Find([]string{"update"})
	require.NoError(t, err)
	assert.Equal(t, "update", cmd.Name())
}
