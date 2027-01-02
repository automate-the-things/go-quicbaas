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

import "fmt"

// NotifySendError is a message that did not reach the notify socket.
type NotifySendError struct {
	Socket string
	Cause  error
}

func (e *NotifySendError) Error() string {
	return fmt.Sprintf("unit: notify %s: %v", e.Socket, e.Cause)
}

func (e *NotifySendError) Unwrap() error { return e.Cause }

// NotifyStateError is a state that Notify does not send, because the node
// agent would drop it.
type NotifyStateError struct {
	Reason string
}

func (e *NotifyStateError) Error() string {
	return "unit: notify state " + e.Reason
}

// WatchdogEnvError is a watchdog variable whose value cannot be read.
type WatchdogEnvError struct {
	Name   string
	Value  string
	Reason string
}

func (e *WatchdogEnvError) Error() string {
	return fmt.Sprintf("unit: %s=%q: %s", e.Name, e.Value, e.Reason)
}
