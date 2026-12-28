//go:build !kubernetes && linux && cgo

package cri

import "github.com/jeremyhahn/go-quicbaas/pkg/kubernetes"

// Server is the stub of a build without the `kubernetes` tag; NewServer never
// returns one.
type Server struct{}

// NewServer returns the kubernetes.ErrNotBuilt error naming the CRI endpoint.
func NewServer(Config) (*Server, error) {
	return nil, kubernetes.Require(kubernetes.ComponentCRI)
}

// Serve returns the kubernetes.ErrNotBuilt error naming the CRI endpoint.
func (*Server) Serve() error { return kubernetes.Require(kubernetes.ComponentCRI) }

// Close does nothing: the stub holds nothing open.
func (*Server) Close() error { return nil }
