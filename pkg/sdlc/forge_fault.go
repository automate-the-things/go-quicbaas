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

package sdlc

import "github.com/jeremyhahn/go-quicbaas/pkg/orchestration"

// FaultForgeUnreachable is a forge that did not answer a call the job needed:
// no response inside the call's deadline, a dropped connection, or a gateway
// reporting the forge behind it unavailable, still so after the adapter's own
// bounded retry and state reconciliation.
//
// It is the forge's host, not the work. A forge under load can miss the client
// deadline and answer normally moments later, so the attempt is refunded and
// the task requeues, bounded like every other requeueing class.
const FaultForgeUnreachable = "forge_unreachable"

// init declares the class to the engine beside the role charters, so a task
// that carries it is explained on a node whose SDLC module is switched off.
func init() {
	if err := orchestration.RegisterFaultClass(orchestration.FaultClass{
		Name:    FaultForgeUnreachable,
		Meaning: "the forge did not answer a call the job needed, even after bounded retries",
		Reason: "the forge did not answer a call this job needed — no response inside the call's " +
			"deadline, a dropped connection, or a gateway reporting it unavailable — after the " +
			"adapter's bounded retries and read-back reconciliation. That is the forge's host, not " +
			"the work, so this attempt was not charged and the task was requeued.",
		Match: ErrForgeUnanswered,
	}); err != nil {
		panic("sdlc: the forge fault class could not be registered: " + err.Error())
	}
}
