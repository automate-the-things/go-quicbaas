package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

func TestNodeOCIRegistry_RefusesMissingObjectStorage(t *testing.T) {
	h, err := nodeOCIRegistry(nil, "quicbaas.test", config.OCIRegistryConfig{})
	require.Error(t, err)
	require.Nil(t, h)
}
