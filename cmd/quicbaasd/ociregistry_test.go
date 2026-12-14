package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNodeOCIRegistry_RefusesMissingObjectStorage(t *testing.T) {
	h, err := nodeOCIRegistry(nil, "quicbaas.test", false)
	require.Error(t, err)
	require.Nil(t, h)
}
