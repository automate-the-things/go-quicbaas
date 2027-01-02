// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package orchestration

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSessionLogFanout_UnsubscribeWhilePublishing: a client that detaches
// while an event is published does not make the publisher send on the closed
// channel, which would end the process.
func TestSessionLogFanout_UnsubscribeWhilePublishing(t *testing.T) {
	fanout := newSessionLogFanout()
	stop := make(chan struct{})
	var publisher sync.WaitGroup
	publisher.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				fanout.publish("tenant", "session", &SessionEvent{})
			}
		}
	})
	for range 2000 {
		_, unsubscribe, err := fanout.subscribe("tenant", "session")
		require.NoError(t, err)
		unsubscribe()
	}
	close(stop)
	publisher.Wait()
}
