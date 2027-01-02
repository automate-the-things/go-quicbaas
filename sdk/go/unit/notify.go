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
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// notifySocketEnv names the unit's notify socket, as sd_notify(3) defines it.
const notifySocketEnv = "NOTIFY_SOCKET"

// notifyMaxDatagram is the longest message the node agent reads; it drops a
// longer one.
const notifyMaxDatagram = 4096

// notifySendTimeout bounds one send: a write blocks while the socket's queue
// is full, and a unit must not hang on its report.
const notifySendTimeout = time.Second

// Notify sends state to the node agent. A state is one or more sd_notify(3)
// assignments, one on each line: "READY=1" when the unit is serving,
// "STOPPING=1" when it ends in order, "STATUS=" and a text, "ERRNO=" and a
// number, and "WATCHDOG=1", which KeepAlive sends.
//
// The socket is the one NOTIFY_SOCKET names; a leading '@' names an abstract
// socket. With the variable absent or empty no node agent started the
// process: Notify sends nothing and returns nil. A value that names no socket
// this process can send to, and a queue that stays full for a second, are a
// NotifySendError. A state with no assignment, or longer than the node agent
// reads, is a NotifyStateError and is not sent.
//
// A nil error says that the message is in the socket's queue, not that the
// node agent has accepted it.
func Notify(state string) error {
	return notify(state, notifySendTimeout)
}

// notify is Notify with its own bound on the send.
func notify(state string, timeout time.Duration) error {
	path := os.Getenv(notifySocketEnv)
	if path == "" {
		return nil
	}
	if strings.Trim(state, "\n") == "" {
		return &NotifyStateError{Reason: "has no assignment"}
	}
	if len(state) > notifyMaxDatagram {
		return &NotifyStateError{Reason: "is longer than " + strconv.Itoa(notifyMaxDatagram) + " bytes"}
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return &NotifySendError{Socket: path, Cause: err}
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return &NotifySendError{Socket: path, Cause: err}
	}
	if _, err := conn.Write([]byte(state)); err != nil {
		return &NotifySendError{Socket: path, Cause: err}
	}
	return nil
}
