//go:build integration

package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestRunnerTrustPaths_CA checks the runner's --tls-ca comes from
// helpers.IntegrationCAFileEnv when set and keeps the docker stack's
// in-container path otherwise.
func TestRunnerTrustPaths_CA(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		t.Setenv(helpers.IntegrationCAFileEnv, "")
		assert.Equal(t, integrationCAPath, runnerCAPath())
	})
	t.Run("set", func(t *testing.T) {
		t.Setenv(helpers.IntegrationCAFileEnv, "/tmp/harness/ca.crt")
		assert.Equal(t, "/tmp/harness/ca.crt", runnerCAPath())
	})
}

// TestRunnerTrustPaths_AdminCert checks the runner's admin client
// certificate and key come from QUICBAAS_TEST_PIV_CERT / _KEY when both are
// set and keep the docker stack's in-container paths otherwise.
func TestRunnerTrustPaths_AdminCert(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		t.Setenv("QUICBAAS_TEST_PIV_CERT", "")
		t.Setenv("QUICBAAS_TEST_PIV_KEY", "")
		cert, key := runnerAdminCertPaths()
		assert.Equal(t, integrationAdminCertPath, cert)
		assert.Equal(t, integrationAdminKeyPath, key)
	})
	t.Run("set", func(t *testing.T) {
		t.Setenv("QUICBAAS_TEST_PIV_CERT", "/tmp/harness/admin.crt")
		t.Setenv("QUICBAAS_TEST_PIV_KEY", "/tmp/harness/admin.key")
		cert, key := runnerAdminCertPaths()
		assert.Equal(t, "/tmp/harness/admin.crt", cert)
		assert.Equal(t, "/tmp/harness/admin.key", key)
	})
	t.Run("cert without key keeps the defaults", func(t *testing.T) {
		t.Setenv("QUICBAAS_TEST_PIV_CERT", "/tmp/harness/admin.crt")
		t.Setenv("QUICBAAS_TEST_PIV_KEY", "")
		cert, key := runnerAdminCertPaths()
		assert.Equal(t, integrationAdminCertPath, cert)
		assert.Equal(t, integrationAdminKeyPath, key)
	})
}
