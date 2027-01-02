package grants

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

func TestWorkloadCredentials_ReadsTheStoredSVIDAndLeaf(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	ctx := callertest.APIContext()

	_, _, err := WorkloadCredentials(ctx, e.secrets, m)
	require.Error(t, err, "nothing is granted yet")
	assert.Contains(t, err.Error(), "read the SVID")

	_, err = e.grant(serviceplane.GrantIdentity).Grant(ctx, m, "")
	require.NoError(t, err)
	_, _, err = WorkloadCredentials(ctx, e.secrets, m)
	require.Error(t, err, "the TLS leaf is not granted yet")
	assert.Contains(t, err.Error(), "read the TLS leaf")

	_, err = e.grant(serviceplane.GrantCertificate).Grant(ctx, m, "")
	require.NoError(t, err)
	svid, leaf, err := WorkloadCredentials(ctx, e.secrets, m)
	require.NoError(t, err)
	assert.NotEmpty(t, svid)
	assert.NotEmpty(t, leaf)
	assert.NotEqual(t, svid, leaf)
}

func TestGrantErrors_NameTheCause(t *testing.T) {
	unknown := &UnknownIssuerError{Issuer: "ca-old"}
	assert.Contains(t, unknown.Error(), "ca-old")
	assert.Contains(t, unknown.Error(), "left to expire")

	ref := &RefError{Kind: serviceplane.GrantIdentity, Ref: "no-serial"}
	assert.Contains(t, ref.Error(), `"no-serial"`)
	assert.Contains(t, ref.Error(), string(serviceplane.GrantIdentity))

	assert.Equal(t, "grants: no trust domain", (&ConfigError{Reason: "no trust domain"}).Error())
	assert.Equal(t, "grants: "+string(serviceplane.GrantName)+": no registry",
		(&ConfigError{Kind: serviceplane.GrantName, Reason: "no registry"}).Error())

	var cfg *ConfigError
	assert.True(t, errors.As(error(&ConfigError{Reason: "x"}), &cfg))
}
