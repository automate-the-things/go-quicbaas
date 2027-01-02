// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package unit

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// receiveTimeout bounds one wait for a datagram that must arrive.
const receiveTimeout = 10 * time.Second

// shortSocketPath is a socket path directly under /tmp: a path under TMPDIR
// can pass the 107 bytes the kernel allows.
func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "qbu")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "n.sock")
}

// listen binds a datagram socket at path, as the node agent does.
func listen(t *testing.T, path string) *net.UnixConn {
	t.Helper()
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// receive is the next datagram on conn.
func receive(t *testing.T, conn *net.UnixConn) string {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(receiveTimeout)))
	buf := make([]byte, 2*notifyMaxDatagram)
	n, err := conn.Read(buf)
	require.NoError(t, err)
	return string(buf[:n])
}

func TestNotify_ReachesTheSocket(t *testing.T) {
	path := shortSocketPath(t)
	conn := listen(t, path)
	t.Setenv(notifySocketEnv, path)

	for _, state := range []string{"READY=1", "STATUS=serving\nREADY=1", "STOPPING=1"} {
		require.NoError(t, Notify(state))
		assert.Equal(t, state, receive(t, conn))
	}
}

func TestNotify_WithoutASocketDoesNothing(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		t.Setenv(notifySocketEnv, "")
		assert.NoError(t, Notify("READY=1"))
	})
	t.Run("absent", func(t *testing.T) {
		t.Setenv(notifySocketEnv, "") // restores the variable after the test
		require.NoError(t, os.Unsetenv(notifySocketEnv))
		assert.NoError(t, Notify("READY=1"))
	})
}

func TestNotify_ASocketThatCannotBeReachedIsAnError(t *testing.T) {
	missing := shortSocketPath(t)
	for name, path := range map[string]string{
		"missing":  missing,
		"too long": "/tmp/" + strings.Repeat("a", 200),
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(notifySocketEnv, path)
			var sendErr *NotifySendError
			require.ErrorAs(t, Notify("READY=1"), &sendErr)
			assert.Equal(t, path, sendErr.Socket)
			assert.Contains(t, sendErr.Error(), path)
		})
	}
	t.Setenv(notifySocketEnv, missing)
	assert.ErrorIs(t, Notify("READY=1"), os.ErrNotExist)
}

func TestNotify_RefusesAStateTheNodeWouldDrop(t *testing.T) {
	path := shortSocketPath(t)
	conn := listen(t, path)
	t.Setenv(notifySocketEnv, path)

	for name, state := range map[string]string{
		"empty":       "",
		"blank lines": "\n\n",
		"too long":    "STATUS=" + strings.Repeat("a", notifyMaxDatagram),
	} {
		t.Run(name, func(t *testing.T) {
			var stateErr *NotifyStateError
			require.ErrorAs(t, Notify(state), &stateErr)
			assert.Contains(t, stateErr.Error(), stateErr.Reason)
		})
	}

	longest := "STATUS=" + strings.Repeat("a", notifyMaxDatagram-len("STATUS="))
	require.NoError(t, Notify(longest))
	assert.Equal(t, longest, receive(t, conn), "a refused state was sent, or the longest state was not")
}

func TestNotify_AFullSocketTimesOut(t *testing.T) {
	path := shortSocketPath(t)
	listen(t, path) // never read
	t.Setenv(notifySocketEnv, path)

	deadline := time.Now().Add(receiveTimeout)
	for time.Now().Before(deadline) {
		err := Notify("WATCHDOG=1")
		if err == nil {
			continue
		}
		var sendErr *NotifySendError
		require.True(t, errors.As(err, &sendErr), "error is %T", err)
		assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
		return
	}
	t.Fatal("a socket that nobody reads never refused a message")
}
