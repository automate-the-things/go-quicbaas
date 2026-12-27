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
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clientVerbFlags lists the client verbs init may print, each with the flags it
// registers. The client is another main package, so its command tree cannot be
// imported here. Sources, to be kept in step:
//
//   - cmd/quicbaas/init_ceremony.go: newInitInitializeCommand,
//     newInitOfficerRegisterCommand
//   - cmd/quicbaas/pin_input.go: addPINFlags (the PIN flags of initialize)
//   - cmd/quicbaas/init.go: newInitClaimCertCommand, newInitClaimShareCommand
//   - cmd/quicbaas/barrier.go: newBarrierUnsealSharesCommand
var clientVerbFlags = map[string][]string{
	"init officer register": {
		"server", "username", "csr", "output", "auth-factor", "auth-ref",
	},
	"init initialize": {
		"server", "so-pin", "so-pin-file", "user-pin", "user-pin-file",
		"threshold", "so", "hostname", "sans", "credential-seal-strategy",
	},
	"init claim-cert":       {"server", "spki-pin", "username", "csr-key", "output"},
	"init claim-share":      {"server", "tls-cert", "tls-key", "username", "output"},
	"barrier unseal-shares": {"share", "shares-file"},
}

// clientVerbRequiredFlags lists the flags each verb refuses to run without, from
// the same source files.
var clientVerbRequiredFlags = map[string][]string{
	"init officer register": {"username", "csr"},
	"init initialize":       {"so-pin-file", "user-pin-file", "threshold", "so"},
	"init claim-cert":       {"username", "csr-key", "output"},
	"init claim-share":      {"username", "tls-cert", "tls-key", "output"},
	"barrier unseal-shares": {"shares-file"},
}

var (
	printedCommandRE = regexp.MustCompile(`\b(quicbaasd?)((?: [a-z][a-z-]*)+)((?: (?:--[a-z-]+|<[^>]+>|[^\s(]+))*)`)
	printedFlagRE    = regexp.MustCompile(`--([a-z][a-z-]*)`)
)

// printedCommand is one command line of the init summary.
type printedCommand struct {
	binary string
	verb   string
	flags  []string
}

// printedSummary renders the summary init prints for f.
func printedSummary(t *testing.T, f *inlineInitFlags) string {
	t.Helper()
	cmd := &cobra.Command{Use: "init"}
	var buf safeBuffer
	cmd.SetErr(&buf)
	printInitSummary(cmd, f, "/data")
	return buf.String()
}

// printedCommands extracts every command from the summary's steps, with a
// continued line joined to the line it continues.
func printedCommands(t *testing.T, summary string) []printedCommand {
	t.Helper()
	_, steps, found := strings.Cut(summary, "Next step")
	require.True(t, found, "the summary names the next step")
	joined := regexp.MustCompile(`\s*\\\n\s*`).ReplaceAllString(steps, " ")

	var commands []printedCommand
	for _, m := range printedCommandRE.FindAllStringSubmatch(joined, -1) {
		c := printedCommand{binary: m[1], verb: strings.TrimSpace(m[2])}
		for _, flag := range printedFlagRE.FindAllStringSubmatch(m[3], -1) {
			c.flags = append(c.flags, flag[1])
		}
		commands = append(commands, c)
	}
	require.NotEmpty(t, commands, "the steps name at least one command")
	return commands
}

// TestPrintInitSummary_StepsNameCommandsThatExist checks each command and flag
// of the printed steps against the CLI, for every strategy init supports, so an
// operator can copy the steps.
func TestPrintInitSummary_StepsNameCommandsThatExist(t *testing.T) {
	for strategy := range supportedBarrierStrategies {
		t.Run(strategy, func(t *testing.T) {
			f := &inlineInitFlags{barrierStrategy: strategy, credentialStrategy: "barrier"}
			if strategy == barrierStrategyShamir {
				f.shares, f.threshold = 5, 3
			}
			commands := printedCommands(t, printedSummary(t, f))

			assert.Equal(t, printedCommand{binary: "quicbaasd", verb: "start", flags: []string{"data-dir"}},
				commands[0], "the first step starts the daemon on the initialized directory")

			for _, c := range commands {
				if c.binary == "quicbaasd" {
					found, rest, err := rootCmd.Find(strings.Fields(c.verb))
					require.NoError(t, err, c.verb)
					require.Empty(t, rest, "quicbaasd has no verb %q", c.verb)
					for _, flag := range c.flags {
						assert.True(t, found.Flags().Lookup(flag) != nil || found.InheritedFlags().Lookup(flag) != nil,
							"quicbaasd %s has no flag --%s", c.verb, flag)
					}
					continue
				}
				known, ok := clientVerbFlags[c.verb]
				if !assert.True(t, ok, "quicbaas has no verb %q for this step", c.verb) {
					continue
				}
				for _, flag := range c.flags {
					assert.Contains(t, known, flag, "quicbaas %s has no flag --%s", c.verb, flag)
				}
				for _, flag := range clientVerbRequiredFlags[c.verb] {
					assert.Contains(t, c.flags, flag, "quicbaas %s needs --%s", c.verb, flag)
				}
			}
		})
	}
}

// TestPrintInitSummary_ShamirStepsInOrder pins the ceremony's order and the
// numbers the operator chose.
func TestPrintInitSummary_ShamirStepsInOrder(t *testing.T) {
	summary := printedSummary(t, &inlineInitFlags{
		barrierStrategy:    barrierStrategyShamir,
		credentialStrategy: "barrier",
		shares:             5,
		threshold:          3,
	})

	var verbs []string
	for _, c := range printedCommands(t, summary) {
		verbs = append(verbs, c.verb)
	}
	assert.Equal(t, []string{
		"start",
		"init officer register",
		"init initialize",
		"init claim-cert",
		"init claim-share",
		"barrier unseal-shares",
	}, verbs)
	assert.Contains(t, summary, "--threshold 3")
	assert.Contains(t, summary, "one --so for each of the 5 officers",
		"the number of shares is the number of officers named")
}

// TestPrintInitSummary_OnlyShamirPrintsTheCeremony verifies the strategies whose
// first boot already ran print the start command alone.
func TestPrintInitSummary_OnlyShamirPrintsTheCeremony(t *testing.T) {
	for strategy := range supportedBarrierStrategies {
		if strategy == barrierStrategyShamir {
			continue
		}
		t.Run(strategy, func(t *testing.T) {
			summary := printedSummary(t, &inlineInitFlags{
				barrierStrategy: strategy, credentialStrategy: "barrier",
			})
			assert.Len(t, printedCommands(t, summary), 1)
			assert.Contains(t, summary, "quicbaasd start --data-dir /data")
		})
	}
}
