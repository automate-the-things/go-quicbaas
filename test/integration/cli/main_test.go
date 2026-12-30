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
	"fmt"
	"os"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestMain runs the package's tests, then deletes the shared fixture tenants
// they provisioned, once, at package end, and releases the Security Officer
// the cache-clear tests run as (ActAsSecurityOfficer). A failed deletion
// fails a run whose tests passed; so does a failed release, which leaves a
// privileged account on the shared cluster.
func TestMain(m *testing.M) {
	code := m.Run()
	if err := DeleteFixtureTenants(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if code == 0 {
			code = 1
		}
	}
	soErr := helpers.ReleaseSecurityOfficer()
	if soErr != nil {
		fmt.Fprintf(os.Stderr, "release security officer: %v\n", soErr)
	}
	os.Exit(helpers.ExitCodeAfterSecurityOfficerRelease(code, soErr))
}
