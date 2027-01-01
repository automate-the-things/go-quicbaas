//go:build linux && cgo

package cri

import (
	"errors"

	"github.com/jeremyhahn/go-quicbaas/internal/containerruntime"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// ErrInvalidConfig reports a Config NewServer cannot serve.
var ErrInvalidConfig = errors.New("cri: invalid server configuration")

// ErrEndpointInUse reports an endpoint path that is taken: another process
// answers on it, or it is not a socket. NewServer never removes either.
var ErrEndpointInUse = errors.New("cri: endpoint path is in use")

// Config configures a Server. Every field is required.
type Config struct {
	// SocketPath is the absolute path of the Unix socket the kubelet dials.
	SocketPath string

	// Runtime is the agent's container runtime, the one its jobs use too. The
	// server never closes it.
	Runtime *containerruntime.Runtime

	// RuntimeVersion is the agent's version, reported to the kubelet.
	RuntimeVersion string

	// Logger receives the server's log lines.
	Logger interfaces.Logger
}
