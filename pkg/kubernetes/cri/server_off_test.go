//go:build !kubernetes && linux && cgo

package cri

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/kubernetes"
)

func TestStubServerReturnsNotBuilt(t *testing.T) {
	srv, err := NewServer(Config{})
	require.ErrorIs(t, err, kubernetes.ErrNotBuilt)
	assert.Nil(t, srv)
	assert.ErrorIs(t, (&Server{}).Serve(), kubernetes.ErrNotBuilt)
	assert.NoError(t, (&Server{}).Close())
}
