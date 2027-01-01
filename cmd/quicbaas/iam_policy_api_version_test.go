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
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	pkgiam "github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// TestIAMPolicyCommands_APIVersionRefusal runs each command that reads a
// policy file on one with another apiVersion. The mock client accepts every
// call, so the refusal is the command's own.
func TestIAMPolicyCommands_APIVersionRefusal(t *testing.T) {
	body := strings.SplitN(updatePolicyYAML, "\n", 2)[1]
	commands := map[string]func(*cobra.Command, []string) error{
		"apply":    runIAMPolicyApplyCommand,
		"update":   runIAMPolicyUpdateCommand,
		"validate": runIAMPolicyValidateCommand,
	}
	for name, run := range commands {
		for _, apiVersion := range []string{"iam.quicbaas.io/v1", "abac.quicbaas.io/v1", "1"} {
			t.Run(name+" "+apiVersion, func(t *testing.T) {
				mock, _ := setupPolicyUpdate(t, "apiVersion: "+apiVersion+"\n"+body)
				mock.policyClient.UpdateFunc = updatedPolicy

				err := run(policyUpdateCmd, nil)
				require.Error(t, err)
				assert.True(t, errors.IsInvalidInput(err), "error = %v, want INVALID_INPUT", err)
				assert.Contains(t, err.Error(), pkgiam.PolicyYAMLAPIVersion)
				assert.Contains(t, err.Error(), pkgiam.PolicyYAMLABACAPIVersion)
			})
		}
	}
}

// Each command sends a file under the abac name as it is.
func TestIAMPolicyCommands_AcceptTheABACAPIVersion(t *testing.T) {
	content := "apiVersion: " + pkgiam.PolicyYAMLABACAPIVersion + "\n" +
		strings.SplitN(updatePolicyYAML, "\n", 2)[1]
	var sent []byte
	commands := map[string]struct {
		run  func(*cobra.Command, []string) error
		mock func(*testMockIAMClient)
	}{
		"apply": {runIAMPolicyApplyCommand, func(m *testMockIAMClient) {
			m.policyClient.CreateFunc = func(_ context.Context, tenantID string, req *iam.CreatePolicyRequest) (*iam.Policy, error) {
				sent = req.SpecYAML
				return &iam.Policy{Name: req.Name, TenantID: tenantID}, nil
			}
		}},
		"update": {runIAMPolicyUpdateCommand, func(m *testMockIAMClient) {
			m.policyClient.UpdateFunc = func(_ context.Context, tenantID, name string, req *iam.UpdatePolicyRequest) (*iam.Policy, error) {
				sent = req.SpecYAML
				return &iam.Policy{Name: name, TenantID: tenantID}, nil
			}
		}},
		"validate": {runIAMPolicyValidateCommand, func(m *testMockIAMClient) {
			m.policyClient.ValidateFunc = func(_ context.Context, _ string, policy *iam.Policy) (*iam.ValidationResult, error) {
				sent = policy.SpecYAML
				return &iam.ValidationResult{Valid: true}, nil
			}
		}},
	}
	for name, command := range commands {
		t.Run(name, func(t *testing.T) {
			sent = nil
			mock, _ := setupPolicyUpdate(t, content)
			command.mock(mock)
			var err error
			captureStdoutOutput(func() { err = command.run(policyUpdateCmd, nil) })
			require.NoError(t, err)
			assert.Equal(t, content, string(sent))
		})
	}
}

// The example in the help of apply is a document the server accepts.
func TestIAMPolicyApply_HelpNamesTheAPIVersion(t *testing.T) {
	assert.Contains(t, newIAMPolicyApplyCommand().Long, "apiVersion: "+pkgiam.PolicyYAMLAPIVersion+"\n")
}
