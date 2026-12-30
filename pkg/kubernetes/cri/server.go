//go:build kubernetes && linux && cgo

package cri

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/mod/semver"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"

	"github.com/jeremyhahn/go-quicbaas/internal/containerruntime"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

const (
	// kubeRuntimeAPIVersion is the VersionResponse.Version the kubelet
	// requires; it refuses a runtime that answers anything else.
	kubeRuntimeAPIVersion = "0.1.0"

	// runtimeName and runtimeAPIVersion name this runtime and the CRI version
	// it serves.
	runtimeName       = "quicbaas"
	runtimeAPIVersion = "v1"

	// unversionedRuntime stands in for an agent version that is not semantic
	// (an unstamped build), which the kubelet cannot parse.
	unversionedRuntime = "0.0.0-dev"

	// maxMessageBytes is the message size the kubelet's own CRI client uses.
	maxMessageBytes = 16 << 20

	// closeGrace is how long Close lets calls in flight finish. It bounds a
	// new connection's handshake too: grpc waits for one even when stopped by
	// force, so a client that connects and says nothing would hold Close.
	closeGrace = 5 * time.Second

	// staleDialTimeout bounds the probe that tells a stale socket from a
	// served one.
	staleDialTimeout = time.Second

	// lockSuffix names the lock file beside the socket.
	lockSuffix = ".lock"
)

// Server serves the CRI runtime service and image service on one Unix socket.
// A call no method here implements answers Unimplemented.
type Server struct {
	runtimeapi.UnimplementedRuntimeServiceServer

	runtime  *containerruntime.Runtime
	version  string
	logger   interfaces.Logger
	grpc     *grpc.Server
	listener net.Listener

	closeOnce sync.Once
	closeErr  error
}

// NewServer binds cfg.SocketPath and returns a server ready to Serve. The
// caller must Close it, whether or not it served. A socket left by a process
// that died is replaced; a path something answers on, or that is not a
// socket, is refused with ErrEndpointInUse.
func NewServer(cfg Config) (*Server, error) {
	switch {
	case !filepath.IsAbs(cfg.SocketPath):
		return nil, fmt.Errorf("%w: socket path %q is not absolute", ErrInvalidConfig, cfg.SocketPath)
	case cfg.Runtime == nil:
		return nil, fmt.Errorf("%w: no container runtime", ErrInvalidConfig)
	case cfg.Logger == nil:
		return nil, fmt.Errorf("%w: no logger", ErrInvalidConfig)
	}
	listener, err := listen(cfg.SocketPath, cfg.Logger, os.Remove)
	if err != nil {
		return nil, err
	}
	s := &Server{
		runtime: cfg.Runtime,
		version: runtimeVersion(cfg.RuntimeVersion),
		logger:  cfg.Logger,
		grpc: grpc.NewServer(
			grpc.MaxRecvMsgSize(maxMessageBytes),
			grpc.MaxSendMsgSize(maxMessageBytes),
			grpc.ConnectionTimeout(closeGrace),
		),
		listener: listener,
	}
	runtimeapi.RegisterRuntimeServiceServer(s.grpc, s)
	runtimeapi.RegisterImageServiceServer(s.grpc, runtimeapi.UnimplementedImageServiceServer{})
	return s, nil
}

// Serve answers calls until Close, then returns nil.
func (s *Server) Serve() error {
	s.logger.Infof("cri: serving runtime.%s on unix://%s", runtimeAPIVersion, s.listener.Addr())
	if err := s.grpc.Serve(s.listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("cri: serve %s: %w", s.listener.Addr(), err)
	}
	return nil
}

// Close stops the server and removes its socket, letting calls in flight
// finish for up to closeGrace. It leaves the container runtime open.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		force := time.AfterFunc(closeGrace, s.grpc.Stop)
		s.grpc.GracefulStop()
		force.Stop()
		// Serve hands the listener to grpc, which has closed it by now.
		if err := s.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			s.closeErr = fmt.Errorf("cri: close %s: %w", s.listener.Addr(), err)
		}
	})
	return s.closeErr
}

// Version names the runtime and the CRI version it serves.
func (s *Server) Version(context.Context, *runtimeapi.VersionRequest) (*runtimeapi.VersionResponse, error) {
	return &runtimeapi.VersionResponse{
		Version:           kubeRuntimeAPIVersion,
		RuntimeName:       runtimeName,
		RuntimeVersion:    s.version,
		RuntimeApiVersion: runtimeAPIVersion,
	}, nil
}

// Status reports the two conditions the kubelet requires. The network is not
// ready: no sandbox network attacher is wired in yet, so a kubelet keeps its
// node NotReady rather than place pods that would have loopback only.
func (s *Server) Status(context.Context, *runtimeapi.StatusRequest) (*runtimeapi.StatusResponse, error) {
	ready := &runtimeapi.RuntimeCondition{Type: runtimeapi.RuntimeReady, Status: s.runtime.IsInitialized()}
	if !ready.Status {
		ready.Reason = "RuntimeNotInitialized"
		ready.Message = "the agent's container runtime is not initialized"
	}
	return &runtimeapi.StatusResponse{Status: &runtimeapi.RuntimeStatus{
		Conditions: []*runtimeapi.RuntimeCondition{ready, {
			Type:    runtimeapi.NetworkReady,
			Status:  false,
			Reason:  "NoSandboxNetworkAttacher",
			Message: "no sandbox network attacher is configured",
		}},
	}}, nil
}

// RuntimeConfig tells the kubelet which cgroup driver to use: the runtime's
// libcontainer engine writes cgroupfs itself.
func (s *Server) RuntimeConfig(context.Context, *runtimeapi.RuntimeConfigRequest) (*runtimeapi.RuntimeConfigResponse, error) {
	return &runtimeapi.RuntimeConfigResponse{
		Linux: &runtimeapi.LinuxRuntimeConfiguration{CgroupDriver: runtimeapi.CgroupDriver_CGROUPFS},
	}, nil
}

// runtimeVersion returns v as the semantic version, without a leading "v",
// that the kubelet parses, or unversionedRuntime when v is not one.
func runtimeVersion(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if !semver.IsValid("v" + v) {
		return unversionedRuntime
	}
	return v
}

// listen binds path for this user and root only. It removes a stale socket
// with remove.
func listen(path string, logger interfaces.Logger, remove func(string) error) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("cri: endpoint directory: %w", err)
	}
	unlock, err := lockEndpoint(path)
	if err != nil {
		return nil, err
	}
	l, err := bind(path, remove)
	if err != nil {
		return nil, errors.Join(err, unlock())
	}
	if err := unlock(); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	self := uint32(os.Geteuid())
	return &peerListener{
		UnixListener: l,
		peerUID:      peerUID,
		allowed:      func(uid uint32) bool { return uid == 0 || uid == self },
		logger:       logger,
	}, nil
}

// bind replaces a stale socket at path. The caller holds path's lock, so the
// socket found stale is still the one removed.
func bind(path string, remove func(string) error) (*net.UnixListener, error) {
	if err := removeStaleSocket(path, remove); err != nil {
		return nil, err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("cri: bind endpoint: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, errors.Join(fmt.Errorf("cri: restrict endpoint: %w", err), l.Close())
	}
	return l, nil
}

// lockEndpoint keeps every other server from taking path until unlock. The
// lock file stays: removing it would let two servers lock different files.
func lockEndpoint(path string) (unlock func() error, err error) {
	file, err := os.OpenFile(path+lockSuffix, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cri: lock endpoint: %w", err)
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			err = fmt.Errorf("%w: another process is taking %s", ErrEndpointInUse, path)
		} else {
			err = fmt.Errorf("cri: lock endpoint %s: %w", path, err)
		}
		return nil, errors.Join(err, file.Close())
	}
	return func() error {
		// Close alone would leave the lock to a child forked meanwhile.
		if err := errors.Join(unix.Flock(int(file.Fd()), unix.LOCK_UN), file.Close()); err != nil {
			return fmt.Errorf("cri: unlock endpoint %s: %w", path, err)
		}
		return nil
	}, nil
}

// removeStaleSocket removes the socket a dead process left at path. Anything
// else there is refused, never removed.
func removeStaleSocket(path string, remove func(string) error) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cri: inspect endpoint: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%w: %s is not a socket", ErrEndpointInUse, path)
	}
	conn, err := net.DialTimeout("unix", path, staleDialTimeout)
	if err == nil {
		return errors.Join(fmt.Errorf("%w: another process serves %s", ErrEndpointInUse, path), conn.Close())
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("%w: cannot tell whether %s is served: %w", ErrEndpointInUse, path, err)
	}
	if err := remove(path); err != nil {
		return fmt.Errorf("cri: remove stale endpoint: %w", err)
	}
	return nil
}

// peerListener accepts only connections from a user allowed names. The
// socket's mode says the same, but it is set after the bind, and a CRI caller
// controls every container on the node.
type peerListener struct {
	*net.UnixListener
	peerUID func(*net.UnixConn) (uint32, error)
	allowed func(uid uint32) bool
	logger  interfaces.Logger
}

// Accept returns the next allowed connection and closes every other one.
func (l *peerListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		uid, err := l.peerUID(conn)
		if err == nil && l.allowed(uid) {
			return conn, nil
		}
		if err != nil {
			l.logger.Warnf("cri: refused a connection: peer credentials: %v", err)
		} else {
			l.logger.Warnf("cri: refused a connection from uid %d", uid)
		}
		if err := conn.Close(); err != nil {
			l.logger.Warnf("cri: close a refused connection: %v", err)
		}
	}
}

// peerUID returns the user the kernel recorded for the other end of conn.
func peerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return cred.Uid, nil
}
