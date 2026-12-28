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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/kubernetes"
)

// TestStartCRIEndpoint_RefusedWithoutARuntime: a build with no in-process
// container runtime refuses a configured endpoint, tagged or not, and starts
// nothing without one.
func TestStartCRIEndpoint_RefusedWithoutARuntime(t *testing.T) {
	stop, err := startCRIEndpoint(&fleet.Config{}, newFleetServeLogger())
	require.NoError(t, err)
	stop()

	_, err = startCRIEndpoint(&fleet.Config{CRIEndpoint: "relative"}, newFleetServeLogger())
	require.ErrorIs(t, err, fleet.ErrConfigInvalidCRIEndpoint)

	want := kubernetes.ErrNotBuilt
	if kubernetes.Enabled {
		want = errCRINeedsLinuxCgo
	}
	_, err = startCRIEndpoint(&fleet.Config{CRIEndpoint: "unix:///run/quicbaas/cri.sock"}, newFleetServeLogger())
	require.ErrorIs(t, err, want)
	assert.ErrorContains(t, err, "/run/quicbaas/cri.sock")
}
