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
	"fmt"
	"path/filepath"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kubernetes"
	"github.com/jeremyhahn/go-quicbaas/pkg/kubernetes/cri"
	"github.com/jeremyhahn/go-quicbaas/pkg/version"
)

// startCRIEndpoint serves the Kubernetes CRI on cfg's endpoint, over the one
// container runtime this agent keeps under its work dir, and returns the
// function that stops it. With no endpoint configured it starts nothing. A
// build without the kubernetes tag refuses a configured endpoint with
// kubernetes.ErrNotBuilt rather than run without it.
func startCRIEndpoint(cfg *fleet.Config, logger interfaces.Logger) (stop func(), err error) {
	socket, err := cfg.CRISocketPath()
	if err != nil {
		return nil, err
	}
	if socket == "" {
		return func() {}, nil
	}
	if err := kubernetes.Require(kubernetes.ComponentCRI); err != nil {
		return nil, fmt.Errorf("cri endpoint %s: %w", socket, err)
	}
	rt, err := sharedInProcessRuntime(filepath.Join(cfg.WorkDir, inProcessRuntimeDirName))
	if err != nil {
		return nil, fmt.Errorf("cri endpoint: container runtime: %w", err)
	}
	srv, err := cri.NewServer(cri.Config{
		SocketPath:     socket,
		Runtime:        rt,
		RuntimeVersion: version.Get().Version,
		Logger:         logger,
	})
	if err != nil {
		return nil, err
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		if err := srv.Serve(); err != nil {
			logger.Errorf("fleet node daemon: %v", err)
		}
	}()
	return func() {
		if err := srv.Close(); err != nil {
			logger.Warnf("fleet node daemon: %v", err)
		}
		<-served
	}, nil
}
