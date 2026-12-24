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
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestRegisterHelp_ExamplesCarryRedirectURI checks that every register example
// passes a redirect URI: the REST API refuses a registration without one.
func TestRegisterHelp_ExamplesCarryRedirectURI(t *testing.T) {
	cases := []struct {
		name        string
		cmd         *cobra.Command
		minExamples int
	}{
		{"iam app register", newIAMAppRegisterCommand(), 3},
		{"oauth2 client register", newOAuth2ClientRegisterCommand(), 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			examples := 0
			for _, line := range strings.Split(strings.ReplaceAll(tc.cmd.Long, "\\\n", " "), "\n") {
				line = strings.TrimSpace(line)
				if !strings.HasPrefix(line, "quicbaas ") {
					continue
				}
				examples++
				if !strings.Contains(line, "--redirect-uri") {
					t.Errorf("example has no --redirect-uri: %s", strings.Join(strings.Fields(line), " "))
				}
			}
			if examples < tc.minExamples {
				t.Errorf("found %d examples, want at least %d", examples, tc.minExamples)
			}
		})
	}
}
