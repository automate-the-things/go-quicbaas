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

//go:build integration

package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// kmsTenantCommand builds a KMS command that runs on every enabled
// transport: unlike the KMS*Command helpers it skips none.
func kmsTenantCommand(name string, args ...string) CommandDef {
	return CommandDef{Name: name, Args: args, Timeout: 10 * time.Second, RequiresUnseal: true}
}

// cliErrorCode returns the code of the error the CLI printed as
// "Error: <CODE>: <message>", or "" when output carries no such line.
func cliErrorCode(output string) string {
	i := strings.Index(output, "Error: ")
	if i < 0 {
		return ""
	}
	code, _, _ := strings.Cut(output[i+len("Error: "):], ":")
	return strings.TrimSpace(code)
}

// kmsTenantVerbs returns every key verb that names a key by id, on id.
func kmsTenantVerbs(id string) []CommandDef {
	return []CommandDef{
		kmsTenantCommand("kms get "+id, "kms", "key", "get", id),
		kmsTenantCommand("kms rotate "+id, "kms", "key", "rotate", id),
		kmsTenantCommand("kms disable "+id, "kms", "key", "disable", id),
		kmsTenantCommand("kms enable "+id, "kms", "key", "enable", id),
		kmsTenantCommand("kms versions "+id, "kms", "key", "versions", id),
		kmsTenantCommand("kms encrypt "+id, "kms", "encrypt", id, "--data", "hello"),
		kmsTenantCommand("kms delete "+id, "kms", "key", "delete", id, "--force"),
	}
}

// kmsKeyState is what the owner reads back of its key: the key's status and
// the number of its versions.
type kmsKeyState struct {
	Status   string
	Versions int
}

// readKMSKeyState reads the state of keyName with `kms key get` and
// `kms key versions`.
func readKMSKeyState(t *testing.T, runner *TestRunner, keyName string) kmsKeyState {
	t.Helper()
	var key struct {
		Metadata struct {
			KeyID  string `json:"key_id"`
			Status string `json:"status"`
		} `json:"metadata"`
	}
	runDEKTenantJSON(t, runner, kmsTenantCommand("kms key get "+keyName,
		"kms", "key", "get", keyName, "--output", "json"), &key)
	require.Contains(t, key.Metadata.KeyID, keyName, "%s: owner's key %s", runner.transport, keyName)
	require.NotEmpty(t, key.Metadata.Status, "%s: status of %s", runner.transport, keyName)

	var listed struct {
		Versions []struct {
			Version uint64 `json:"version"`
		} `json:"versions"`
	}
	runDEKTenantJSON(t, runner, kmsTenantCommand("kms key versions "+keyName,
		"kms", "key", "versions", keyName, "--output", "json"), &listed)
	require.NotEmpty(t, listed.Versions, "%s: versions of %s", runner.transport, keyName)
	return kmsKeyState{Status: key.Metadata.Status, Versions: len(listed.Versions)}
}

// TestKMSTenantNotFound proves that a tenant admin naming another tenant's
// KMS key gets NOT_FOUND, the same answer a missing key id gets, on every
// key verb and every enabled transport, and that the owner's key keeps its
// status and its versions.
func TestKMSTenantNotFound(t *testing.T) {
	RunForAllTransports(t, "KeyNotFound", func(t *testing.T, owner *TestRunner) {
		owner.ActAsTenantAdmin(SharedTenantKey(t, "kms-owner"))

		keyName := UniqueKey("kms-tenant-key")
		_, stderr, err := owner.Run(kmsTenantCommand("kms key generate "+keyName,
			"kms", "key", "generate", keyName, "--algorithm", "AES-256-GCM"))
		require.NoError(t, err, "%s: owner generates %s: %s", owner.transport, keyName, stderr)
		t.Cleanup(func() {
			owner.Run(kmsTenantCommand("cleanup "+keyName, "kms", "key", "delete", keyName, "--force"))
		})

		before := readKMSKeyState(t, owner, keyName)

		other := NewTestRunner(t, owner.transport, owner.address)
		require.NoError(t, other.Authenticate(), "%s: authenticate the other tenant's runner", owner.transport)
		other.ActAsTenantAdmin(SharedTenantKey(t, "kms-other"))

		missingID := UniqueKey("kms-missing")
		missing := kmsTenantVerbs(missingID)
		for i, cmd := range kmsTenantVerbs(keyName) {
			stdout, stderr, err := other.Run(cmd)
			require.Error(t, err, "%s: %s as another tenant must fail: %s", owner.transport, cmd.Name, stdout+stderr)
			got := cliErrorCode(stdout + stderr)

			mstdout, mstderr, merr := other.Run(missing[i])
			require.Error(t, merr, "%s: %s on a missing id must fail: %s", owner.transport, missing[i].Name, mstdout+mstderr)
			want := cliErrorCode(mstdout + mstderr)

			require.Equal(t, "NOT_FOUND", got, "%s: %s as another tenant: %s", owner.transport, cmd.Name, stdout+stderr)
			require.Equal(t, want, got, "%s: %s as another tenant answers unlike a missing id", owner.transport, cmd.Name)
		}

		require.Equal(t, before, readKMSKeyState(t, owner, keyName),
			"%s: status and versions of %s after the other tenant's calls", owner.transport, keyName)
	})
}
