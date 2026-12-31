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

//go:build !linux || !cgo

package main

import (
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kubernetes"
)

// errCRINeedsLinuxCgo refuses a CRI endpoint on an agent that has no container
// runtime to serve it over.
var errCRINeedsLinuxCgo = errors.New("needs an agent built for linux with cgo")

// startCRIEndpoint refuses a configured CRI endpoint: this build has no
// in-process container runtime. With none configured it starts nothing.
func startCRIEndpoint(cfg *fleet.Config, _ interfaces.Logger) (stop func(), err error) {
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
	return nil, fmt.Errorf("cri endpoint %s: %w", socket, errCRINeedsLinuxCgo)
}
