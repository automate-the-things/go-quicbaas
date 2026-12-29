// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

//go:build integration && fleet_runtime

package fleet_runtime_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
)

// TestIntegration_SandboxPolicy is a table-driven test that drives every
// combination of:
//
//	3 daemon sandbox policies × 3 request modes × 2 tenant-override options × 2 runtime-availability states
//
// = 36 combinations (some produce identical outcomes and validate the OR of paths).
//
// For each combination the test asserts either:
//   - The spawn succeeds and the resolved SandboxMode matches the expected value.
//   - The spawn fails with *sandboxpolicy.SandboxModeViolationError.
func TestIntegration_SandboxPolicy(t *testing.T) {
	req := func(mode sandboxpolicy.SandboxMode) *orchestration.SpawnRequest {
		return &orchestration.SpawnRequest{
			WorkDir:        t.TempDir(),
			SandboxMode:    mode,
			ContainerImage: "ghcr.io/test/acp:latest", // pre-set so image lookup doesn't fail
		}
	}

	type tc struct {
		name           string
		daemonPolicy   sandboxpolicy.SandboxPolicy
		requestMode    sandboxpolicy.SandboxMode
		tenantOverride *sandboxpolicy.SandboxPolicy
		hasContainerRT bool

		// wantBootRefusal is true when the daemon cannot even be built:
		// a required policy on a host with no container runtime satisfies
		// nothing, so fleet.NewRuntime refuses it at boot rather than
		// leaving it to fail one dispatched spawn at a time
		// (go-quicbaas#732).
		wantBootRefusal bool
		// wantErr is true when a SandboxModeViolationError is expected.
		wantErr bool
		// wantMode is the resolved mode expected on success.
		wantMode sandboxpolicy.SandboxMode
	}

	policyOptIn := sandboxpolicy.SandboxPolicyOptIn
	policyPref := sandboxpolicy.SandboxPolicyPreferred
	policyRequired := sandboxpolicy.SandboxPolicyRequired

	cases := []tc{
		// ── SandboxPolicyOptIn ──────────────────────────────────────────────
		{
			name:         "optin/default/no-override/no-rt",
			daemonPolicy: policyOptIn, requestMode: sandboxpolicy.SandboxModeDefault,
			tenantOverride: nil, hasContainerRT: false,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeNone,
		},
		{
			name:         "optin/default/no-override/has-rt",
			daemonPolicy: policyOptIn, requestMode: sandboxpolicy.SandboxModeDefault,
			tenantOverride: nil, hasContainerRT: true,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeNone,
		},
		{
			name:         "optin/required/no-override/has-rt",
			daemonPolicy: policyOptIn, requestMode: sandboxpolicy.SandboxModeRequired,
			tenantOverride: nil, hasContainerRT: true,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeRequired,
		},
		{
			name:         "optin/required/no-override/no-rt",
			daemonPolicy: policyOptIn, requestMode: sandboxpolicy.SandboxModeRequired,
			tenantOverride: nil, hasContainerRT: false,
			wantErr: true, // no container runtime → violation
		},
		{
			name:         "optin/none/no-override/no-rt",
			daemonPolicy: policyOptIn, requestMode: sandboxpolicy.SandboxModeNone,
			tenantOverride: nil, hasContainerRT: false,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeNone,
		},
		// tenant override tightens to Required
		{
			name:         "optin/default/tenant-required/has-rt",
			daemonPolicy: policyOptIn, requestMode: sandboxpolicy.SandboxModeDefault,
			tenantOverride: &policyRequired, hasContainerRT: true,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeRequired,
		},
		{
			name:         "optin/none/tenant-required/has-rt",
			daemonPolicy: policyOptIn, requestMode: sandboxpolicy.SandboxModeNone,
			tenantOverride: &policyRequired, hasContainerRT: true,
			wantErr: true, // override requires sandbox; NONE is forbidden
		},

		// ── SandboxPolicyPreferred ──────────────────────────────────────────
		{
			name:         "preferred/default/no-override/has-rt",
			daemonPolicy: policyPref, requestMode: sandboxpolicy.SandboxModeDefault,
			tenantOverride: nil, hasContainerRT: true,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeRequired,
		},
		{
			name:         "preferred/default/no-override/no-rt",
			daemonPolicy: policyPref, requestMode: sandboxpolicy.SandboxModeDefault,
			tenantOverride: nil, hasContainerRT: false,
			// Preferred falls back to None when no runtime available.
			wantErr: false, wantMode: sandboxpolicy.SandboxModeNone,
		},
		{
			name:         "preferred/required/no-override/has-rt",
			daemonPolicy: policyPref, requestMode: sandboxpolicy.SandboxModeRequired,
			tenantOverride: nil, hasContainerRT: true,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeRequired,
		},
		{
			name:         "preferred/none/no-override/has-rt",
			daemonPolicy: policyPref, requestMode: sandboxpolicy.SandboxModeNone,
			tenantOverride: nil, hasContainerRT: true,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeNone,
		},
		{
			name:         "preferred/default/tenant-optin/has-rt",
			daemonPolicy: policyPref, requestMode: sandboxpolicy.SandboxModeDefault,
			tenantOverride: &policyOptIn, hasContainerRT: true,
			// Tenant override drops policy to OptIn → default resolves to None.
			wantErr: false, wantMode: sandboxpolicy.SandboxModeNone,
		},
		{
			name:         "preferred/none/tenant-required/has-rt",
			daemonPolicy: policyPref, requestMode: sandboxpolicy.SandboxModeNone,
			tenantOverride: &policyRequired, hasContainerRT: true,
			wantErr: true, // tenant required policy; NONE forbidden
		},

		// ── SandboxPolicyRequired ───────────────────────────────────────────
		{
			name:         "required/default/no-override/has-rt",
			daemonPolicy: policyRequired, requestMode: sandboxpolicy.SandboxModeDefault,
			tenantOverride: nil, hasContainerRT: true,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeRequired,
		},
		{
			name:         "required/default/no-override/no-rt",
			daemonPolicy: policyRequired, requestMode: sandboxpolicy.SandboxModeDefault,
			tenantOverride: nil, hasContainerRT: false,
			wantBootRefusal: true, // required policy + no runtime → refuse at boot
		},
		{
			name:         "required/required/no-override/has-rt",
			daemonPolicy: policyRequired, requestMode: sandboxpolicy.SandboxModeRequired,
			tenantOverride: nil, hasContainerRT: true,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeRequired,
		},
		{
			name:         "required/none/no-override/has-rt",
			daemonPolicy: policyRequired, requestMode: sandboxpolicy.SandboxModeNone,
			tenantOverride: nil, hasContainerRT: true,
			wantErr: true, // NONE forbidden under Required policy
		},
		{
			name:         "required/none/no-override/no-rt",
			daemonPolicy: policyRequired, requestMode: sandboxpolicy.SandboxModeNone,
			tenantOverride: nil, hasContainerRT: false,
			wantBootRefusal: true,
		},
		// tenant override relaxes to Preferred
		{
			name:         "required/none/tenant-preferred/has-rt",
			daemonPolicy: policyRequired, requestMode: sandboxpolicy.SandboxModeNone,
			tenantOverride: &policyPref, hasContainerRT: true,
			// Override wins: Preferred allows explicit None.
			wantErr: false, wantMode: sandboxpolicy.SandboxModeNone,
		},
		{
			name:         "required/default/tenant-optin/has-rt",
			daemonPolicy: policyRequired, requestMode: sandboxpolicy.SandboxModeDefault,
			tenantOverride: &policyOptIn, hasContainerRT: true,
			wantErr: false, wantMode: sandboxpolicy.SandboxModeNone,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			runtime, err := fleet.NewRuntime(fleet.RuntimeConfig{
				Backends: map[string]orchestration.AgentBackend{
					"acp": &stubAgentBackend{backendType: "acp"},
				},
				ContainerRuntime: &stubContainerRuntime{available: tc.hasContainerRT},
				SandboxPolicy:    tc.daemonPolicy,
				ImageMap:         map[string]string{"acp": "ghcr.io/test/acp:latest"},
				Logger:           &testLogger{t: t},
			})
			if tc.wantBootRefusal {
				require.ErrorIs(t, err, fleet.ErrRuntimeSandboxRequiredNoRuntime,
					"a daemon that must sandbox and cannot must be refused at boot")
				require.Nil(t, runtime)
				return
			}
			require.NoError(t, err)

			spawnReq := req(tc.requestMode)

			_, spawnErr := runtime.Spawn(
				context.Background(),
				"tenant-test",
				tc.tenantOverride,
				"acp",
				spawnReq,
			)

			if tc.wantErr {
				require.Error(t, spawnErr, "expected a violation error but got nil")
				var violation *sandboxpolicy.SandboxModeViolationError
				assert.True(t, errors.As(spawnErr, &violation),
					"error must be *SandboxModeViolationError, got %T: %v", spawnErr, spawnErr)
			} else {
				require.NoError(t, spawnErr, "expected success but got error")
				assert.Equal(t, tc.wantMode, spawnReq.SandboxMode,
					"resolved sandbox mode mismatch")
			}
		})
	}
}

// TestIntegration_SandboxPolicy_DefaultDaemonPolicy verifies that a daemon
// constructed without an explicit SandboxPolicy defaults to the zero value
// (SandboxPolicyOptIn) and honours it.
func TestIntegration_SandboxPolicy_DefaultDaemonPolicy(t *testing.T) {
	runtime, err := fleet.NewRuntime(fleet.RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{
			"acp": &stubAgentBackend{backendType: "acp"},
		},
		ContainerRuntime: &stubContainerRuntime{available: false},
		// SandboxPolicy zero value = SandboxPolicyOptIn
		Logger: &testLogger{t: t},
	})
	require.NoError(t, err)

	assert.Equal(t, sandboxpolicy.SandboxPolicyOptIn, runtime.SandboxResolver().Policy(),
		"default policy must be SandboxPolicyOptIn")
}
