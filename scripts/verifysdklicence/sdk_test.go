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
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

// TestSDKCarriesTheNotice runs the gate over the SDK of this repository with
// the exceptions it ships with.
func TestSDKCarriesTheNotice(t *testing.T) {
	var stdout, stderr strings.Builder
	if code := run([]string{"-root", "../../sdk/go"}, exceptions, &stdout, &stderr); code != gate.ExitClean {
		t.Errorf("exit %d, want %d\n%s%s", code, gate.ExitClean, stdout.String(), stderr.String())
	}
}
