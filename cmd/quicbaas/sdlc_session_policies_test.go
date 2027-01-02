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
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdlcSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// storingSDLCClient reads back the binding it was last sent, as the server
// does.
type storingSDLCClient struct{ *mockSDLCClient }

func (c storingSDLCClient) Binding(context.Context, string, string) (*sdlcSDK.ProjectBinding, error) {
	stored := c.bound.Binding
	return &stored, nil
}

// captureSDLCOutput returns what fn prints to standard output.
func captureSDLCOutput(t *testing.T, fn func() error) []byte {
	t.Helper()
	read, write, err := os.Pipe()
	require.NoError(t, err)
	original := os.Stdout
	os.Stdout = write
	runErr := fn()
	os.Stdout = original
	require.NoError(t, write.Close())
	out, err := io.ReadAll(read)
	require.NoError(t, err)
	require.NoError(t, runErr)
	return out
}

// TestSDLCBind_AFileKeepsTheSessionPolicies binds a file that sets the
// telemetry, the deny rules and the security scan, reads the binding back,
// and binds what was printed.
func TestSDLCBind_AFileKeepsTheSessionPolicies(t *testing.T) {
	mc := &mockSDLCClient{}
	withSDLCMock(t, mc)
	sdlcClientFactory = func() (sdlcSDK.Client, error) { return storingSDLCClient{mc}, nil }
	want := map[string]any{
		"telemetry":        map[string]any{"endpoint": "https://otel.example.test:4318", "protocol": "http/json"},
		"managed_settings": map[string]any{"deny": []any{"WebFetch", "Bash(curl:*)"}},
		"security_scan":    map[string]any{"weekly": true, "labels": []any{"security"}},
	}
	sdlcFile = filepath.Join(t.TempDir(), "binding.yaml")
	content := []byte(`forge:
  type: gitea
  owner: acme
  repo: api
open_pr_cap: 3
telemetry:
  endpoint: https://otel.example.test:4318
  protocol: http/json
managed_settings:
  deny:
    - WebFetch
    - Bash(curl:*)
security_scan:
  weekly: true
  labels: [security]
`)
	for _, step := range []string{"bind", "rebind"} {
		require.NoError(t, os.WriteFile(sdlcFile, content, 0o600))
		captureSDLCOutput(t, func() error { return runSDLCBind(nil, []string{"proj-1"}) })
		content = captureSDLCOutput(t, func() error { return runSDLCBinding(nil, []string{"proj-1"}) })
		var got map[string]any
		require.NoError(t, json.Unmarshal(content, &got), step)
		for name, policy := range want {
			assert.Equal(t, policy, got[name], "%s after the %s", name, step)
		}
	}
}

// TestFormatSDLCBinding_NamesTheSessionPolicies: the table says what each
// policy is set to, and "not set" for a binding without it.
func TestFormatSDLCBinding_NamesTheSessionPolicies(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, formatSDLCBinding(&sdlcSDK.ProjectBinding{ProjectID: "proj-1"}, "table", &out))
	assert.Regexp(t, `(?m)^Session telemetry:\s+not set$`, out.String())
	assert.Regexp(t, `(?m)^Deny rules:\s+not set$`, out.String())
	assert.Regexp(t, `(?m)^Weekly security scan:\s+off$`, out.String())

	var binding sdlcSDK.ProjectBinding
	require.NoError(t, json.Unmarshal([]byte(`{
		"telemetry": {"endpoint": "https://otel.example.test:4318"},
		"managed_settings": {"deny": ["WebFetch", "Bash(curl:*)"]},
		"security_scan": {"weekly": true, "labels": ["security", "audit"]}
	}`), &binding))
	out.Reset()
	require.NoError(t, formatSDLCBinding(&binding, "table", &out))
	assert.Regexp(t, `(?m)^Session telemetry:\s+https://otel\.example\.test:4318 \(default protocol\)$`, out.String())
	assert.Regexp(t, `(?m)^Deny rules:\s+WebFetch; Bash\(curl:\*\)$`, out.String())
	assert.Regexp(t, `(?m)^Weekly security scan:\s+on, labels: security, audit$`, out.String())
}
