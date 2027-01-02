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

// Package unit is the unit's side of the unit runtime contract: what a unit's
// own code calls to report to the node agent that supervises it.
//
// The node agent names a notify socket in the unit's environment and reads
// sd_notify(3) messages from it. A unit reports that it is serving with
// Notify("READY=1") and that it is ending in order with Notify("STOPPING=1").
// A unit with a watchdog must also report within its interval, or the node
// agent restarts it; KeepAlive does that until its context ends.
//
// The node agent believes only the unit's main process. A message from
// another process, a child of the unit included, is dropped without an error
// to its sender.
//
// Outside a node agent nothing is reported and nothing fails, so the same
// program also runs by hand.
package unit
