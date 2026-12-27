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

//go:build integration

package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// placementConsentList is the JSON of `fleet placement consent list`: the
// SDK's ListFleetPlacementConsentsResponse as is.
type placementConsentList struct {
	Requests []json.RawMessage `json:"requests"`
	Count    int64             `json:"count"`
}

// placementConsentListCommand lists the tenant's placement consent requests,
// filtered by state when state is not empty.
func placementConsentListCommand(state string) CommandDef {
	args := []string{"fleet", "placement", "consent", "list", "--output", "json"}
	name := "fleet placement consent list"
	if state != "" {
		args = append(args, "--state", state)
		name += " --state " + state
	}
	return CommandDef{
		Name:          name,
		Args:          args,
		ExpectSuccess: true,
		Timeout:       30 * time.Second,
	}
}

// placementConsentAnswerCommand answers a consent request with the given
// decision flags (--grant, --refuse or both).
func placementConsentAnswerCommand(id string, flags ...string) CommandDef {
	args := append([]string{"fleet", "placement", "consent", "answer", id}, flags...)
	return CommandDef{
		Name:          "fleet placement consent answer " + strings.Join(flags, " "),
		Args:          args,
		ExpectSuccess: false,
		Timeout:       30 * time.Second,
	}
}

// requirePlacementConsentFails runs cmd, requires it to fail and returns its
// stdout and stderr.
func requirePlacementConsentFails(t *testing.T, runner *TestRunner, cmd CommandDef, why string) (string, string) {
	t.Helper()
	cmd.Name += " (" + why + ")"
	cmd.ExpectSuccess = false
	stdout, stderr, err := runner.Run(cmd)
	require.Error(t, err, "[%s] %s succeeded but must fail: stdout=%s stderr=%s", runner.transport, cmd.Name, stdout, stderr)
	return stdout, stderr
}

func TestFleetPlacementConsentCLI(t *testing.T) {
	RunForAllTransports(t, "Consent", func(t *testing.T, runner *TestRunner) {
		// Fleet verbs are tenant-only: act in a fresh tenant as its admin,
		// the only role that holds placement:consent. A fresh tenant has
		// no placement consent requests.
		runner.ActAsTenantAdmin(UniqueKey("placement-consent"))
		tr := runner.transport

		for _, state := range []string{"", "pending"} {
			cmd := placementConsentListCommand(state)
			stdout, stderr, err := runner.Run(cmd)
			require.NoError(t, err, "[%s] %s failed: stdout=%s stderr=%s", tr, cmd.Name, stdout, stderr)
			var list placementConsentList
			require.NoError(t, json.Unmarshal([]byte(stdout), &list),
				"[%s] %s: stdout is not the expected JSON: stdout=%s stderr=%s", tr, cmd.Name, stdout, stderr)
			assert.Equal(t, int64(0), list.Count, "[%s] %s: a fresh tenant has no consent requests", tr, cmd.Name)
			assert.Empty(t, list.Requests, "[%s] %s: a fresh tenant lists no consent requests", tr, cmd.Name)
		}

		unknown := UniqueKey("no-such-consent")

		stdout, stderr := requirePlacementConsentFails(t, runner,
			placementConsentAnswerCommand(unknown, "--grant"), "unknown consent id")
		out := strings.ToLower(stdout + stderr)
		assert.True(t, strings.Contains(out, "not found") || strings.Contains(out, "not_found"),
			"[%s] answering an unknown consent id must be not found: stdout=%s stderr=%s", tr, stdout, stderr)

		stdout, stderr = requirePlacementConsentFails(t, runner,
			placementConsentAnswerCommand(unknown, "--grant", "--refuse"), "both decisions")
		assert.Contains(t, stderr, "give exactly one of --grant or --refuse",
			"[%s] --grant with --refuse must be refused before any call: stdout=%s", tr, stdout)

		op := runner.NewTenantOperatorSession()
		runner.AsTenantOperator(op, func() {
			stdout, stderr := requirePlacementConsentFails(t, runner,
				placementConsentAnswerCommand(unknown, "--grant"), "operator holds no placement:consent")
			assert.Contains(t, stdout+stderr, "FORBIDDEN",
				"[%s] a caller without placement:consent must be denied: stdout=%s stderr=%s", tr, stdout, stderr)
		})
	})
}
