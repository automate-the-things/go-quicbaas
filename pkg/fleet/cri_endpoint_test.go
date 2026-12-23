package fleet

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfig_CRISocketPath(t *testing.T) {
	for endpoint, want := range map[string]string{
		"":                              "",
		"  ":                            "",
		"/run/quicbaas/cri.sock":        "/run/quicbaas/cri.sock",
		"unix:///run/quicbaas/cri.sock": "/run/quicbaas/cri.sock",
	} {
		got, err := (&Config{CRIEndpoint: endpoint}).CRISocketPath()
		require.NoError(t, err, "%q", endpoint)
		assert.Equal(t, want, got)
	}
	for _, endpoint := range []string{
		"cri.sock", "unix://", "unix://cri.sock", "unix:///", "/", "tcp://127.0.0.1:1234", "/" + strings.Repeat("a", maxUnixSocketPath),
	} {
		_, err := (&Config{CRIEndpoint: endpoint}).CRISocketPath()
		assert.ErrorIs(t, err, ErrConfigInvalidCRIEndpoint, "%q", endpoint)
	}
}
