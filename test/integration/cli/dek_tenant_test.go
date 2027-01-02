// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration

package cli

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	dekTenantPlaintextValue = "dek-it-plaintext"
	dekTenantAADValue       = "order-42"
	dekTenantWrongAADValue  = "order-43"

	// dekTenantID is the tenant with a key file on every node: dek_tenants in
	// certfixture/topology.json.
	dekTenantID = "dek-tenant"

	// dekTenantNoKeyMessage is go-qrdb's answer for a tenant with no usable
	// key file (keywrap.KeyAccessError).
	dekTenantNoKeyMessage = "key reference could not be resolved to a usable key"
)

// dekTenantStatus is the subset of `dek tenant status --output json` the
// keyring test asserts on.
type dekTenantStatus struct {
	CurrentVersion uint64 `json:"current_version"`
	Versions       []struct {
		Version   uint64     `json:"version"`
		RetiredAt *time.Time `json:"retired_at"`
	} `json:"versions"`
}

// dekTenantSealed is the JSON view of `dek tenant encrypt` and `rewrap`.
type dekTenantSealed struct {
	Ciphertext  string `json:"ciphertext"`
	Version     uint64 `json:"version"`
	FromVersion uint64 `json:"from_version"`
	ToVersion   uint64 `json:"to_version"`
}

// dekTenantOpened is the JSON view of `dek tenant decrypt`. The CLI prints
// the plaintext as a string, not base64.
type dekTenantOpened struct {
	Plaintext string `json:"plaintext"`
	Version   uint64 `json:"version"`
}

// runDEKTenantJSON runs cmd, requires it to succeed and decodes its JSON
// stdout into out.
func runDEKTenantJSON(t *testing.T, runner *TestRunner, cmd CommandDef, out any) {
	t.Helper()
	stdout, stderr, err := runner.Run(cmd)
	require.NoError(t, err, "[%s] %s failed: stdout=%s stderr=%s", runner.transport, cmd.Name, stdout, stderr)
	require.NoError(t, json.Unmarshal([]byte(stdout), out),
		"[%s] %s: stdout is not the expected JSON: stdout=%s stderr=%s", runner.transport, cmd.Name, stdout, stderr)
}

// requireDEKTenantFails runs cmd as a negative case and requires it to fail.
func requireDEKTenantFails(t *testing.T, runner *TestRunner, cmd CommandDef, why string) {
	t.Helper()
	cmd.Name += " (" + why + ")"
	cmd.ExpectSuccess = false
	stdout, stderr, err := runner.Run(cmd)
	require.Error(t, err, "[%s] %s succeeded but must fail: stdout=%s stderr=%s", runner.transport, cmd.Name, stdout, stderr)
}

// TestDEKTenantKeyring drives the tenant DEK keyring through
// `quicbaas dek tenant` on every transport in the tenant the nodes hold a key
// file for, with two of its identities: the tenant admin manages the keyring
// (status, rotate, retire) and a tenant operator uses it (encrypt, decrypt, rewrap), as go-qrdb's
// Admin role holds no data-encryption grant. It covers the lifecycle, the
// AAD binding, the refusal to retire the current version, and that a
// ciphertext under a retired version is unreadable while its rewrapped copy
// opens.
func TestDEKTenantKeyring(t *testing.T) {
	RunForAllTransports(t, "TenantKeyring", func(t *testing.T, runner *TestRunner) {
		// The nodes hold a key file for this one tenant, so the transports
		// share it and its keyring grows: versions are counted from the
		// version the keyring is at. TestDEKTenantKeyring_NoKeyFile covers a
		// fresh tenant. The tenant admin rotates and retires; a tenant operator
		// of the same tenant encrypts, decrypts and rewraps.
		runner.ActAsTenantAdmin(FixedPackageTenant(dekTenantID))
		tr := runner.transport

		var status dekTenantStatus
		runDEKTenantJSON(t, runner, DEKTenantStatusCommand(), &status)
		first := status.CurrentVersion + 1
		second := first + 1

		op := runner.NewTenantOperatorSession()

		status = dekTenantStatus{}
		runDEKTenantJSON(t, runner, DEKTenantRotateCommand(), &status)
		require.Equal(t, first, status.CurrentVersion, "[%s] the first rotate creates the next version", tr)

		requireDEKTenantFails(t, runner, DEKTenantEncryptCommand(dekTenantPlaintextValue, dekTenantAADValue), "admin holds no dek:encrypt")

		var ct1 dekTenantSealed
		var opened dekTenantOpened
		runner.AsTenantOperator(op, func() {
			runDEKTenantJSON(t, runner, DEKTenantEncryptCommand(dekTenantPlaintextValue, dekTenantAADValue), &ct1)
			require.NotEmpty(t, ct1.Ciphertext, "[%s] encrypt returned no ciphertext", tr)
			require.Equal(t, first, ct1.Version, "[%s] encrypt seals under the current version", tr)

			runDEKTenantJSON(t, runner, DEKTenantDecryptCommand(ct1.Ciphertext, dekTenantAADValue), &opened)
			assert.Equal(t, dekTenantPlaintextValue, opened.Plaintext, "[%s] decrypt of ct1", tr)
			assert.Equal(t, first, opened.Version, "[%s] decrypt of ct1 reports its version", tr)

			requireDEKTenantFails(t, runner, DEKTenantDecryptCommand(ct1.Ciphertext, dekTenantWrongAADValue), "wrong aad")
		})

		status = dekTenantStatus{}
		runDEKTenantJSON(t, runner, DEKTenantRotateCommand(), &status)
		require.Equal(t, second, status.CurrentVersion, "[%s] the second rotate creates the version after it", tr)

		var ct2 dekTenantSealed
		runner.AsTenantOperator(op, func() {
			runDEKTenantJSON(t, runner, DEKTenantRewrapCommand(ct1.Ciphertext, dekTenantAADValue), &ct2)
			// The rewrapped copy must be under the second version before the first is
			// retired below. These checks are fatal: were ct2 still under
			// the first, a non-fatal check would let the test go on and fail
			// only at the last decrypt, as "key version 1 is retired" (#3394),
			// which names the retire instead of the rewrap that went wrong.
			require.NotEmpty(t, ct2.Ciphertext, "[%s] rewrap returned no ciphertext", tr)
			require.Equal(t, first, ct2.FromVersion, "[%s] rewrap from version", tr)
			require.Equal(t, second, ct2.ToVersion, "[%s] rewrap to version", tr)
			require.NotEqual(t, ct1.Ciphertext, ct2.Ciphertext, "[%s] rewrap must return a new ciphertext", tr)

			// The version decrypt reports is the one in ct2's own header, so
			// this proves the ciphertext, not only the rewrap's reply, is
			// under the second version.
			opened = dekTenantOpened{}
			runDEKTenantJSON(t, runner, DEKTenantDecryptCommand(ct2.Ciphertext, dekTenantAADValue), &opened)
			assert.Equal(t, dekTenantPlaintextValue, opened.Plaintext, "[%s] decrypt of the rewrapped ct2", tr)
			require.Equal(t, second, opened.Version, "[%s] decrypt of ct2 reports the second version", tr)
		})

		requireDEKTenantFails(t, runner, DEKTenantRetireCommand(second), "current version")

		status = dekTenantStatus{}
		runDEKTenantJSON(t, runner, DEKTenantRetireCommand(first), &status)

		status = dekTenantStatus{}
		runDEKTenantJSON(t, runner, DEKTenantStatusCommand(), &status)
		require.Equal(t, second, status.CurrentVersion, "[%s] retire keeps the current version", tr)
		retired := map[uint64]bool{}
		for _, v := range status.Versions {
			retired[v.Version] = v.RetiredAt != nil
		}
		require.Contains(t, retired, first, "[%s] status lists the first version", tr)
		require.Contains(t, retired, second, "[%s] status lists the second version", tr)
		assert.True(t, retired[first], "[%s] the first version is retired", tr)
		assert.False(t, retired[second], "[%s] the second version is not retired", tr)

		runner.AsTenantOperator(op, func() {
			// The proof that retirement makes data unreadable: ct1 was sealed
			// under the first version, whose key is now destroyed.
			requireDEKTenantFails(t, runner, DEKTenantDecryptCommand(ct1.Ciphertext, dekTenantAADValue), "retired version")

			opened = dekTenantOpened{}
			runDEKTenantJSON(t, runner, DEKTenantDecryptCommand(ct2.Ciphertext, dekTenantAADValue), &opened)
			assert.Equal(t, dekTenantPlaintextValue, opened.Plaintext, "[%s] the rewrapped ct2 still opens after retire", tr)
		})
	})
}

// TestDEKTenantKeyring_NoKeyFile covers, on every transport, a tenant created
// after the nodes were prepared: no node holds a key file for it, so its
// status answers with no version and a rotate is refused, saying that no
// usable key is provisioned, and creates none.
func TestDEKTenantKeyring_NoKeyFile(t *testing.T) {
	RunForAllTransports(t, "TenantKeyringNoKeyFile", func(t *testing.T, runner *TestRunner) {
		runner.ActAsTenantAdmin(SharedTenantKey(t, "dek-no-key"))
		tr := runner.transport

		requireNoVersion := func(when string) {
			t.Helper()
			var status dekTenantStatus
			runDEKTenantJSON(t, runner, DEKTenantStatusCommand(), &status)
			require.Zero(t, status.CurrentVersion, "[%s] %s: no current version", tr, when)
			require.Empty(t, status.Versions, "[%s] %s: no versions", tr, when)
		}
		requireNoVersion("a fresh tenant")

		rotate := DEKTenantRotateCommand()
		rotate.Name += " (no key file)"
		rotate.ExpectSuccess = false
		stdout, stderr, err := runner.Run(rotate)
		require.Error(t, err, "[%s] a rotate with no key file must fail: stdout=%s stderr=%s", tr, stdout, stderr)
		require.Contains(t, stdout+stderr, dekTenantNoKeyMessage, "[%s] the refusal names the cause", tr)

		requireNoVersion("after the refused rotate")
	})
}
