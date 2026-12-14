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

// cliErrorCode returns the code of the error the CLI printed, upper-cased,
// or "" when output carries no such line. It reads both shapes the CLI
// prints: "Error: <CODE>: <message>" and the grpc client's
// "Error: grpc: <code>: <message>".
func cliErrorCode(output string) string {
	i := strings.Index(output, "Error: ")
	if i < 0 {
		return ""
	}
	fields := strings.Split(output[i+len("Error: "):], ":")
	code := strings.TrimSpace(fields[0])
	if code == "grpc" && len(fields) > 1 {
		code = strings.TrimSpace(fields[1])
	}
	return strings.ToUpper(code)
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

// TestKMSTenantNotFound proves that a tenant admin naming another tenant's
// KMS key gets NOT_FOUND, the same answer a missing key id gets, on every
// key verb and every enabled transport, and that the owner's key is left
// intact.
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

		stdout, stderr, err := owner.Run(kmsTenantCommand("kms key get "+keyName, "kms", "key", "get", keyName))
		require.NoError(t, err, "%s: owner reads %s after the other tenant's calls: %s", owner.transport, keyName, stderr)
		require.Contains(t, stdout, keyName, "%s: owner's key %s", owner.transport, keyName)
	})
}
