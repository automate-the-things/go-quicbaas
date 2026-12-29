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

package orchestration

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// TestAgentGoneError_ContainerCarriesItsExit: a containerized session whose
// stream closed reports the exit its runtime gave, and reads it BEFORE the
// teardown — after procCancel the only status left would be the kill's.
func TestAgentGoneError_ContainerCarriesItsExit(t *testing.T) {
	t.Parallel()
	cancelled := false
	sess := &acpSession{
		containerID:    "ctr-1",
		containerImage: "img",
		procCancel:     func() { cancelled = true },
		containerExit: func(context.Context) container.ContainerExit {
			if cancelled {
				t.Error("the exit was read after the container was torn down")
			}
			return container.ContainerExit{Known: true, Code: 2}
		},
	}
	err := (&ACPBackend{}).agentGoneError(sess)
	var closed *container.ContainerStreamClosedError
	if !errors.As(err, &closed) {
		t.Fatalf("err = %T(%v), want *ContainerStreamClosedError", err, err)
	}
	if !closed.WorkerCrashed() || closed.Exit.Code != 2 {
		t.Errorf("exit = %+v, want the worker's own status 2", closed.Exit)
	}
	if !cancelled {
		t.Error("the container was not torn down")
	}
}

// TestAgentGoneError_ContainerWithoutAnExitIsTransportLoss: a runtime that
// cannot say how the container ended leaves the exit unknown, which is never a
// crash.
func TestAgentGoneError_ContainerWithoutAnExitIsTransportLoss(t *testing.T) {
	t.Parallel()
	sess := &acpSession{containerID: "ctr-1", containerImage: "img"}
	err := (&ACPBackend{}).agentGoneError(sess)
	var closed *container.ContainerStreamClosedError
	if !errors.As(err, &closed) {
		t.Fatalf("err = %T(%v), want *ContainerStreamClosedError", err, err)
	}
	if closed.Exit.Known || closed.WorkerCrashed() {
		t.Errorf("exit = %+v, want unknown", closed.Exit)
	}
}
