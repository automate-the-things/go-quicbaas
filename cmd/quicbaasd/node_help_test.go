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

package main

import (
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

var (
	exampleEnv         = regexp.MustCompile(`(QUICBAAS_[A-Z_]+)="([^"]+)"`)
	exampleNodeID      = regexp.MustCompile(`--node-id (\d+)`)
	exampleRaftAddress = regexp.MustCompile(`--raft-address (\S+)`)
)

// nodeExample returns the one example of text that starts a node with the
// given discovery method. Examples are separated by blank lines.
func nodeExample(t *testing.T, text, discovery string) string {
	t.Helper()
	var found []string
	for _, block := range strings.Split(text, "\n\n") {
		if strings.Contains(block, "quicbaasd node ") && strings.Contains(block, "--discovery "+discovery) {
			found = append(found, block)
		}
	}
	require.Len(t, found, 1, "examples with --discovery %s", discovery)
	return found[0]
}

// The examples of a static and a Kubernetes cluster must give the node its
// members. Each one's variable is set here and read the way the daemon reads
// it, so the name and the form of the entries are those of the code.
func TestNodeExamplesSetTheMembers(t *testing.T) {
	cliDoc, err := os.ReadFile(filepath.Join("..", "..", "docs", "multiprotocol-api", "cli.md"))
	require.NoError(t, err)

	for _, tc := range []struct{ name, text, discovery string }{
		{"help static", nodeCmd.Long, "static"},
		{"help kubernetes", nodeCmd.Long, "kubernetes"},
		{"cli.md static", string(cliDoc), "static"},
		{"cli.md kubernetes", string(cliDoc), "kubernetes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			example := nodeExample(t, tc.text, tc.discovery)
			assert.NotContains(t, example, "--join-addresses", "the flag adds no member")

			env := exampleEnv.FindStringSubmatch(example)
			require.NotNil(t, env, "the example sets no variable:\n%s", example)
			assert.Equal(t, "QUICBAAS_RAFT_JOIN_ADDRESSES", env[1])

			origCfg := cfg
			t.Cleanup(func() { cfg = origCfg })
			cfg = config.Default()
			cfg.Raft.JoinAddresses = nil
			t.Setenv(env[1], env[2])
			require.NoError(t, parseSpecialEnvVars())

			members := cfg.Raft.JoinAddresses
			require.Len(t, members, 3)
			for _, member := range members {
				id, addr, ok := strings.Cut(member, "=")
				require.True(t, ok, "%q has no node ID, so it is no member", member)
				assert.Regexp(t, `^[1-9]\d*$`, id)
				_, _, err := net.SplitHostPort(addr)
				assert.NoError(t, err)
			}

			id := exampleNodeID.FindStringSubmatch(example)
			addr := exampleRaftAddress.FindStringSubmatch(example)
			require.NotNil(t, id, "--node-id")
			require.NotNil(t, addr, "--raft-address")
			assert.Contains(t, members, id[1]+"="+addr[1], "the node itself is a member")
		})
	}
}

// The help and its page say where the members come from and what the flag does.
func TestNodeHelpNamesTheMemberSetting(t *testing.T) {
	assert.Contains(t, nodeCmd.Long, "QUICBAAS_RAFT_JOIN_ADDRESSES")
	flag := nodeCmd.Flags().Lookup("join-addresses")
	require.NotNil(t, flag)
	assert.Contains(t, flag.Usage, "QUICBAAS_RAFT_JOIN_ADDRESSES")
}
