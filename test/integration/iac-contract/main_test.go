//go:build integration

package iaccontract

import (
	"fmt"
	"os"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// TestMain runs the package's tests, then deletes the shared fixture tenants
// the CLI runner provisioned for them (cli.DeleteFixtureTenants), once, at
// package end. A failed deletion fails a run whose tests passed.
func TestMain(m *testing.M) {
	code := m.Run()
	if err := cli.DeleteFixtureTenants(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
