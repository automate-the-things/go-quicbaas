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

package config

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// composeGPUOverlay is the one shipped Compose file without a server: it only
// adds a GPU to the Ollama service.
const composeGPUOverlay = "docker-compose.gpu.yml"

type composeFile struct {
	Services map[string]composeService `yaml:"services"`
}

type composeService struct {
	Command     any `yaml:"command"`
	Environment any `yaml:"environment"`
}

// environment returns the variables of a service. Compose refuses a list item
// that is not a string, and an unquoted item that contains ": " is a mapping.
func (c composeService) environment() (map[string]string, error) {
	env := map[string]string{}
	switch e := c.Environment.(type) {
	case nil:
	case map[string]any:
		for k, v := range e {
			if v == nil {
				v = ""
			}
			env[k] = fmt.Sprint(v)
		}
	case []any:
		for i, item := range e {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("environment item %d is a %T, not a string: %v", i, item, item)
			}
			k, v, _ := strings.Cut(text, "=")
			env[k] = v
		}
	default:
		return nil, fmt.Errorf("environment is a %T, not a list or a map", e)
	}
	return env, nil
}

// isServer reports whether the service runs a QuicBaaS node.
func (c composeService) isServer(env map[string]string) bool {
	var binary string
	switch cmd := c.Command.(type) {
	case string:
		if fields := strings.Fields(cmd); len(fields) > 0 {
			binary = fields[0]
		}
	case []any:
		if len(cmd) > 0 {
			binary = fmt.Sprint(cmd[0])
		}
	}
	if path.Base(binary) == "quicbaasd" {
		return true
	}
	for k := range env {
		if strings.HasPrefix(k, "QUICBAAS_SERVER_") || strings.HasPrefix(k, "QUICBAAS_SEAL_") {
			return true
		}
	}
	return false
}

// sealPassphraseVar is a variable no node reads: a node without a TPM starts
// sealed and is unsealed over the API.
const sealPassphraseVar = "QUICBAAS_SEAL_PASSPHRASE"

// testStackCompose lists the Compose files of the test stacks. Only the rule
// that no service sets sealPassphraseVar holds for them, because one of their
// servers has no seal on purpose.
var testStackCompose = []string{
	"../../test/integration/docker-compose.integration.yml",
	"../../sdk/go/test/integration/docker-compose.yml",
}

// TestShippedCompose_EnvironmentIsStrings fails when Compose would refuse a
// shipped file, when a service sets a seal passphrase no node reads, or when a
// server in a shipped file has no seal and so refuses every secret.
func TestShippedCompose_EnvironmentIsStrings(t *testing.T) {
	docker, err := filepath.Glob("../../configs/docker/*.y*ml")
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(docker), 5, "Compose files in configs/docker")
	agents, err := filepath.Glob("../../deployments/agents/docker-compose*.yml")
	require.NoError(t, err)
	require.NotEmpty(t, agents, "Compose files in deployments/agents")

	files := append([]string{"../../docker-compose.yml"}, docker...)
	files = append(files, agents...)
	files = append(files, testStackCompose...)
	for _, file := range files {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile(file)
			require.NoError(t, err)
			var compose composeFile
			require.NoError(t, yaml.Unmarshal(raw, &compose), "parsing %s", file)
			require.NotEmpty(t, compose.Services, "%s has no service", file)

			servers := 0
			for name, service := range compose.Services {
				env, err := service.environment()
				if !assert.NoError(t, err, "%s: service %s", file, name) {
					servers++ // reported above; its variables cannot be read
					continue
				}
				assert.NotContains(t, env, sealPassphraseVar, "%s: service %s sets %s, which no node reads", file, name, sealPassphraseVar)
				if !service.isServer(env) {
					continue
				}
				servers++
				if slices.Contains(testStackCompose, file) {
					continue
				}
				assert.Equal(t, "true", env["QUICBAAS_SEAL_ENABLED"], "%s: service %s: QUICBAAS_SEAL_ENABLED", file, name)
				assert.Equal(t, "auto", env["QUICBAAS_SEAL_STRATEGY"], "%s: service %s: QUICBAAS_SEAL_STRATEGY", file, name)
			}
			if filepath.Base(file) != composeGPUOverlay {
				assert.Positive(t, servers, "%s has no QuicBaaS server", file)
			}
		})
	}
}
