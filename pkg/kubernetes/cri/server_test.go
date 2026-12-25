//go:build kubernetes && linux && cgo

package cri

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"

	"github.com/jeremyhahn/go-quicbaas/internal/containerruntime"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// testLogger writes the levels the server uses to the test log.
type testLogger struct {
	interfaces.Logger
	t *testing.T
}

func (l testLogger) Infof(format string, args ...any) { l.t.Logf(format, args...) }
func (l testLogger) Warnf(format string, args ...any) { l.t.Logf(format, args...) }

func testRuntime(t *testing.T) *containerruntime.Runtime {
	t.Helper()
	cfg := containerruntime.RuntimeConfigUnder(t.TempDir())
	cfg.GraphDriverName = "vfs" // overlay needs root
	rt, err := containerruntime.NewRuntime(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rt.Close()) })
	return rt
}

// socketPath is short enough to bind whatever TMPDIR is.
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cri")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
	return filepath.Join(dir, "cri.sock")
}

func testConfig(t *testing.T) Config {
	t.Helper()
	return Config{SocketPath: socketPath(t), Runtime: testRuntime(t), RuntimeVersion: "v1.2.3", Logger: testLogger{t: t}}
}

// serve starts a server on cfg and returns a connection to its socket.
func serve(t *testing.T, cfg Config) *grpc.ClientConn {
	t.Helper()
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()
	conn, err := grpc.NewClient("unix://"+cfg.SocketPath, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, conn.Close())
		assert.NoError(t, srv.Close())
		assert.NoError(t, <-served)
	})
	return conn
}

func callContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestServerServesVersionAndStatusOnUnixSocket(t *testing.T) {
	cfg := testConfig(t)
	client, ctx := runtimeapi.NewRuntimeServiceClient(serve(t, cfg)), callContext(t)

	info, err := os.Stat(cfg.SocketPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	v, err := client.Version(ctx, &runtimeapi.VersionRequest{})
	require.NoError(t, err)
	assert.Equal(t, "0.1.0", v.Version, "the kubelet refuses any other value")
	assert.Equal(t, "quicbaas", v.RuntimeName)
	assert.Equal(t, "1.2.3", v.RuntimeVersion)
	assert.Equal(t, "v1", v.RuntimeApiVersion)

	conditions := func() map[string]*runtimeapi.RuntimeCondition {
		st, err := client.Status(ctx, &runtimeapi.StatusRequest{})
		require.NoError(t, err)
		got := map[string]*runtimeapi.RuntimeCondition{}
		for _, c := range st.Status.Conditions {
			got[c.Type] = c
		}
		require.Len(t, got, 2)
		return got
	}
	got := conditions()
	assert.True(t, got[runtimeapi.RuntimeReady].Status)
	assert.False(t, got[runtimeapi.NetworkReady].Status, "no attacher: the network is not ready")
	assert.Equal(t, "NoSandboxNetworkAttacher", got[runtimeapi.NetworkReady].Reason)

	rc, err := client.RuntimeConfig(ctx, &runtimeapi.RuntimeConfigRequest{})
	require.NoError(t, err)
	assert.Equal(t, runtimeapi.CgroupDriver_CGROUPFS, rc.Linux.CgroupDriver)

	require.NoError(t, cfg.Runtime.Close())
	got = conditions()
	assert.False(t, got[runtimeapi.RuntimeReady].Status, "a closed runtime is not ready")
	assert.Equal(t, "RuntimeNotInitialized", got[runtimeapi.RuntimeReady].Reason)
}

func TestCheckpointAndRestoreAnswerUnimplemented(t *testing.T) {
	client, ctx := runtimeapi.NewRuntimeServiceClient(serve(t, testConfig(t))), callContext(t)
	for name, call := range map[string]func() error{
		"CheckpointContainer": func() error {
			_, err := client.CheckpointContainer(ctx, &runtimeapi.CheckpointContainerRequest{})
			return err
		},
		"CheckpointPod": func() error {
			_, err := client.CheckpointPod(ctx, &runtimeapi.CheckpointPodRequest{})
			return err
		},
		"RestorePod": func() error {
			_, err := client.RestorePod(ctx, &runtimeapi.RestorePodRequest{})
			return err
		},
	} {
		err := call()
		assert.Equal(t, codes.Unimplemented, status.Code(err), name)
		assert.ErrorContains(t, err, name+" is not supported by this runtime")
	}
}

// The image service is registered, and pulls nothing until its slice lands.
func TestImageServiceAnswersUnimplemented(t *testing.T) {
	_, err := runtimeapi.NewImageServiceClient(serve(t, testConfig(t))).PullImage(callContext(t), &runtimeapi.PullImageRequest{})
	require.Equal(t, codes.Unimplemented, status.Code(err))
	assert.NotContains(t, err.Error(), "unknown service")
}

func TestNewServerRefusesInvalidConfig(t *testing.T) {
	good := testConfig(t)
	for name, change := range map[string]func(*Config){
		"empty path":    func(c *Config) { c.SocketPath = "" },
		"relative path": func(c *Config) { c.SocketPath = "cri.sock" },
		"no runtime":    func(c *Config) { c.Runtime = nil },
		"no logger":     func(c *Config) { c.Logger = nil },
	} {
		cfg := good
		change(&cfg)
		_, err := NewServer(cfg)
		assert.ErrorIs(t, err, ErrInvalidConfig, name)
	}
	assert.NoFileExists(t, good.SocketPath)
}

func TestNewServerRefusesATakenPath(t *testing.T) {
	cfg := testConfig(t)
	require.NoError(t, os.WriteFile(cfg.SocketPath, []byte("keep"), 0o600))
	_, err := NewServer(cfg)
	require.ErrorIs(t, err, ErrEndpointInUse)
	kept, err := os.ReadFile(cfg.SocketPath)
	require.NoError(t, err)
	assert.Equal(t, "keep", string(kept))
	require.NoError(t, os.Remove(cfg.SocketPath))

	conn := serve(t, cfg)
	_, err = NewServer(cfg)
	require.ErrorIs(t, err, ErrEndpointInUse)
	_, err = runtimeapi.NewRuntimeServiceClient(conn).Version(callContext(t), &runtimeapi.VersionRequest{})
	assert.NoError(t, err, "the first server still answers")
}

func TestNewServerReportsAnUnusableDirectory(t *testing.T) {
	cfg := testConfig(t)
	file := filepath.Join(filepath.Dir(cfg.SocketPath), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	cfg.SocketPath = filepath.Join(file, "cri.sock")
	_, err := NewServer(cfg)
	assert.ErrorContains(t, err, "endpoint directory")
}

func TestNewServerReplacesAStaleSocketAndCloseRemovesIt(t *testing.T) {
	cfg := testConfig(t)
	leaveStaleSocket(t, cfg.SocketPath)

	// Never served: Close alone releases the socket, and twice is harmless.
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.Close())
	require.NoError(t, srv.Close())
	_, err = os.Lstat(cfg.SocketPath)
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.NoError(t, srv.Serve(), "a closed server does not serve")
	assert.True(t, cfg.Runtime.IsInitialized(), "Close leaves the runtime open")
}

// A client that connects and says nothing must not hold the agent's stop.
func TestCloseDoesNotWaitForASilentClient(t *testing.T) {
	cfg := testConfig(t)
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()
	silent, err := net.Dial("unix", cfg.SocketPath)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, silent.Close()) })
	// Connections are accepted in order: an answer on a later one means the
	// silent one was accepted.
	conn, err := grpc.NewClient("unix://"+cfg.SocketPath, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	_, err = runtimeapi.NewRuntimeServiceClient(conn).Version(callContext(t), &runtimeapi.VersionRequest{})
	require.NoError(t, err)

	closed := make(chan error, 1)
	go func() { closed <- srv.Close() }()
	select {
	case err := <-closed:
		assert.NoError(t, err)
		assert.NoError(t, <-served)
	case <-time.After(4 * closeGrace):
		t.Fatal("Close still waits for the silent client")
	}
}

// leaveStaleSocket leaves at path the socket of a process that died.
func leaveStaleSocket(t *testing.T, path string) {
	t.Helper()
	dead, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	dead.SetUnlinkOnClose(false)
	require.NoError(t, dead.Close())
	_, err = os.Lstat(path)
	require.NoError(t, err, "the dead process left its socket")
}

// Agents that start at once on one stale socket must not remove each other's.
func TestOnlyOneOfManyServersTakesAStaleSocket(t *testing.T) {
	cfg := testConfig(t)
	for range 100 {
		leaveStaleSocket(t, cfg.SocketPath)
		type result struct {
			srv *Server
			err error
		}
		start, results := make(chan struct{}), make(chan result)
		const servers = 8
		for range servers {
			go func() {
				<-start
				srv, err := NewServer(cfg)
				results <- result{srv, err}
			}()
		}
		close(start)
		var won []*Server
		for range servers {
			if r := <-results; r.err == nil {
				won = append(won, r.srv)
			} else {
				assert.ErrorIs(t, r.err, ErrEndpointInUse)
			}
		}
		for _, srv := range won {
			assert.NoError(t, srv.Close())
		}
		require.Len(t, won, 1)
	}
}

func TestNewServerRefusesWhileAnotherTakesTheEndpoint(t *testing.T) {
	cfg := testConfig(t)
	leaveStaleSocket(t, cfg.SocketPath)
	unlock, err := lockEndpoint(cfg.SocketPath)
	require.NoError(t, err)
	_, err = NewServer(cfg)
	require.ErrorIs(t, err, ErrEndpointInUse)
	_, err = os.Lstat(cfg.SocketPath)
	assert.NoError(t, err, "the refused server removed nothing")
	require.NoError(t, unlock())

	srv, err := NewServer(cfg)
	require.NoError(t, err)
	assert.NoError(t, srv.Close())
}

func TestNewServerReportsAnUnusableLock(t *testing.T) {
	cfg := testConfig(t)
	require.NoError(t, os.Mkdir(cfg.SocketPath+lockSuffix, 0o700))
	_, err := NewServer(cfg)
	assert.ErrorContains(t, err, "lock endpoint")
	assert.NoFileExists(t, cfg.SocketPath)
}

// A socket whose owner cannot be told, here one that is not a stream, is
// refused and left in place.
func TestNewServerRefusesASocketItCannotProbe(t *testing.T) {
	cfg := testConfig(t)
	other, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: cfg.SocketPath, Net: "unixgram"})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, other.Close()) })
	_, err = NewServer(cfg)
	require.ErrorIs(t, err, ErrEndpointInUse)
	assert.ErrorContains(t, err, "cannot tell whether")
	_, err = os.Lstat(cfg.SocketPath)
	assert.NoError(t, err)
}

// The failure is passed in: no file mode keeps root from removing a socket.
func TestNewServerReportsAStaleSocketItCannotRemove(t *testing.T) {
	path := socketPath(t)
	leaveStaleSocket(t, path)
	_, err := listen(path, testLogger{t: t}, func(name string) error {
		assert.Equal(t, path, name)
		return &os.PathError{Op: "remove", Path: name, Err: os.ErrPermission}
	})
	require.ErrorIs(t, err, os.ErrPermission)
	assert.ErrorContains(t, err, "remove stale endpoint")
	info, err := os.Lstat(path)
	require.NoError(t, err, "the stale socket is still there")
	assert.Equal(t, os.ModeSocket, info.Mode().Type())

	unlock, err := lockEndpoint(path)
	require.NoError(t, err, "the failed start released the endpoint")
	assert.NoError(t, unlock())
}

// A caller whose user cannot be read is refused like one not allowed.
func TestServerRefusesACallerItCannotIdentify(t *testing.T) {
	cfg := testConfig(t)
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	l, ok := srv.listener.(*peerListener)
	require.True(t, ok)
	l.peerUID = func(conn *net.UnixConn) (uint32, error) {
		return 0, errors.New("no credentials")
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()
	conn, err := net.Dial("unix", cfg.SocketPath)
	require.NoError(t, err)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	_, err = conn.Read(make([]byte, 1))
	require.Error(t, err)
	assert.NotErrorIs(t, err, os.ErrDeadlineExceeded, "the server closes the connection")

	unixConn, ok := conn.(*net.UnixConn)
	require.True(t, ok)
	assert.NoError(t, conn.Close())
	_, err = peerUID(unixConn)
	assert.Error(t, err, "a closed connection names no user")
	assert.NoError(t, srv.Close())
	assert.NoError(t, <-served)
}

func TestServerRefusesAnotherUser(t *testing.T) {
	cfg := testConfig(t)
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	l, ok := srv.listener.(*peerListener)
	require.True(t, ok)
	self := uint32(os.Geteuid())
	assert.True(t, l.allowed(self))
	assert.True(t, l.allowed(0))
	assert.False(t, l.allowed(self+4242))

	seen := make(chan uint32, 1)
	l.allowed = func(uid uint32) bool {
		seen <- uid
		return false
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()
	conn, err := net.Dial("unix", cfg.SocketPath)
	require.NoError(t, err)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	assert.Equal(t, self, <-seen)
	_, err = conn.Read(make([]byte, 1))
	require.Error(t, err)
	assert.NotErrorIs(t, err, os.ErrDeadlineExceeded, "the server closes a refused connection")
	assert.NoError(t, conn.Close())
	assert.NoError(t, srv.Close())
	assert.NoError(t, <-served)
}

func TestRuntimeVersionIsSemantic(t *testing.T) {
	for in, want := range map[string]string{
		"1.0.0": "1.0.0", "v1.2.3-alpha": "1.2.3-alpha", "": "0.0.0-dev", "dev": "0.0.0-dev", "3313001c0": "0.0.0-dev",
	} {
		assert.Equal(t, want, runtimeVersion(in), in)
	}
}
