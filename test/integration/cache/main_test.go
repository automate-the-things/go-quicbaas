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

//go:build integration && quic

package cache

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestMain releases the tenant the multiprotocol suite's tenant principal is
// provisioned in, and the system-tenant principals: the Security Officer its
// cache writes run as and the Admin-only user the refusal tests run as. They
// outlive every test, so no t.Cleanup can delete them. It carries the build
// constraint of the files of this package that enrol a principal.
func TestMain(m *testing.M) {
	code := m.Run()
	if err := helpers.ReleaseDataPlaneTenants(); err != nil {
		fmt.Fprintf(os.Stderr, "release data-plane tenants: %v\n", err)
	}
	// A system-tenant user left behind is a privileged account on the shared
	// cluster: a failed release of either fails the suite.
	soErr := helpers.ReleaseSecurityOfficer()
	if soErr != nil {
		fmt.Fprintf(os.Stderr, "release security officer: %v\n", soErr)
	}
	adminErr := helpers.ReleaseSystemAdminOnly()
	if adminErr != nil {
		fmt.Fprintf(os.Stderr, "release system admin-only principal: %v\n", adminErr)
	}
	os.Exit(helpers.ExitCodeAfterSecurityOfficerRelease(code, errors.Join(soErr, adminErr)))
}
