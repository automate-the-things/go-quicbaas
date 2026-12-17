//go:build integration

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

package cli

import (
	"fmt"
	"time"
)

// PolicyPutCommand stores a policy document from an inline JSON spec.
func PolicyPutCommand(kind, name string, version uint64, spec string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("policy put %s %s", kind, name),
		Args:           []string{"policy", "put", kind, name, "--version", fmt.Sprintf("%d", version), "--spec", spec},
		ExpectSuccess:  true,
		ExpectOutput:   []string{kind, name},
		Timeout:        10 * time.Second,
		RequiresUnseal: true,
	}
}

// PolicyGetCommand reads a policy document back as JSON.
func PolicyGetCommand(kind, name string, expectOutput ...string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("policy get %s %s", kind, name),
		Args:           []string{"policy", "get", kind, name, "-o", "json"},
		ExpectSuccess:  true,
		ExpectOutput:   append([]string{name}, expectOutput...),
		Timeout:        10 * time.Second,
		RequiresUnseal: true,
	}
}
