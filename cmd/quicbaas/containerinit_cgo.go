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

//go:build linux && cgo

package main

import (
	"context"
	"path/filepath"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/internal/containerruntime"
	"github.com/jeremyhahn/go-quicbaas/internal/inprocessruntime"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// registerInProcessContainerRuntime registers internal/containerruntime as the
// agent's in-process runtime through internal/inprocessruntime (no
// --container-runtime value selects it, and "auto" never takes it). It lives here,
// in the agent's main package, because quicbaasd links pkg/fleet too and
// must never link the runtime.
func registerInProcessContainerRuntime() {
	inprocessruntime.Register(newInProcessContainerRuntime)
}

// inProcessRuntimes holds the open in-process runtime of each root. Two
// runtimes on one root would each miss the other's containers, so the job path
// and the CRI endpoint share one, open for the life of the process.
var inProcessRuntimes = struct {
	sync.Mutex
	byRoot map[string]*containerruntime.Runtime
}{byRoot: map[string]*containerruntime.Runtime{}}

// sharedInProcessRuntime returns the one in-process runtime with all of its
// state under root, starting it on the first call.
func sharedInProcessRuntime(root string) (*containerruntime.Runtime, error) {
	inProcessRuntimes.Lock()
	defer inProcessRuntimes.Unlock()
	root = filepath.Clean(root)
	if rt := inProcessRuntimes.byRoot[root]; rt != nil && rt.IsInitialized() {
		return rt, nil
	}
	rt, err := containerruntime.NewRuntime(context.Background(), containerruntime.RuntimeConfigUnder(root))
	if err != nil {
		return nil, err
	}
	inProcessRuntimes.byRoot[root] = rt
	return rt, nil
}

// newInProcessContainerRuntime serves the shared in-process runtime under root
// as the orchestration contract.
func newInProcessContainerRuntime(root string, _ interfaces.Logger) (orchestration.ContainerRuntime, error) {
	rt, err := sharedInProcessRuntime(root)
	if err != nil {
		return nil, err
	}
	return containerruntime.NewJobRuntime(rt), nil
}

// runContainerInit runs the container init when the agent was re-executed
// as one by the in-process container runtime, and reports whether it did.
// It must run before anything else in main: the init takes over the process.
func runContainerInit() bool {
	return containerruntime.RunContainerInit()
}
