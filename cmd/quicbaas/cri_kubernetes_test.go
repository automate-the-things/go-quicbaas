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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/internal/containerruntime"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/kubernetes"
)

// TestFleetServeCRIEndpointFlag: --cri-endpoint beats the file's cri_endpoint,
// a bad one is refused at validation, and the resolved endpoint is served by a
// build with the kubernetes tag and refused by any other.
func TestFleetServeCRIEndpointFlag(t *testing.T) {
	orig := serveCRIEndpoint
	t.Cleanup(func() { serveCRIEndpoint = orig })
	path := writeServeConfig(t, serveConfigBody+"cri_endpoint: /run/file/cri.sock\n")

	cfg, err := resolveServeConfig(parsedServeCommand(t, "--config", path).Flags())
	require.NoError(t, err)
	assert.Equal(t, "/run/file/cri.sock", cfg.CRIEndpoint)

	cfg, err = resolveServeConfig(parsedServeCommand(t, "--config", path, "--cri-endpoint", "cri.sock").Flags())
	require.NoError(t, err)
	require.ErrorIs(t, cfg.Validate(), fleet.ErrConfigInvalidCRIEndpoint)

	dir, err := os.MkdirTemp("/tmp", "cri")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
	socket := filepath.Join(dir, "cri.sock")
	cfg, err = resolveServeConfig(parsedServeCommand(t, "--config", path, "--cri-endpoint", "unix://"+socket).Flags())
	require.NoError(t, err)
	require.NoError(t, cfg.Validate())
	cfg.WorkDir = t.TempDir()

	if !kubernetes.Enabled {
		_, err := startCRIEndpoint(cfg, newFleetServeLogger())
		require.ErrorIs(t, err, kubernetes.ErrNotBuilt)
		assert.ErrorContains(t, err, socket)
		assert.NoFileExists(t, socket)
		assert.NoDirExists(t, filepath.Join(cfg.WorkDir, inProcessRuntimeDirName), "a refused endpoint starts no runtime")
		return
	}

	// The runtime the job path would use, opened here on vfs: overlay needs root.
	root := filepath.Join(cfg.WorkDir, inProcessRuntimeDirName)
	rtCfg := containerruntime.RuntimeConfigUnder(root)
	rtCfg.GraphDriverName = "vfs"
	rt, err := containerruntime.NewRuntime(context.Background(), rtCfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rt.Close()) })
	inProcessRuntimes.Lock()
	inProcessRuntimes.byRoot[root] = rt
	inProcessRuntimes.Unlock()
	shared, err := sharedInProcessRuntime(root)
	require.NoError(t, err)
	require.Same(t, rt, shared, "the job path and the CRI share one runtime")

	stop, err := startCRIEndpoint(cfg, newFleetServeLogger())
	require.NoError(t, err)
	info, err := os.Stat(socket)
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&os.ModeSocket)
	_, err = startCRIEndpoint(cfg, newFleetServeLogger())
	require.Error(t, err, "the endpoint is taken")
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("the endpoint did not stop")
	}
	assert.NoFileExists(t, socket)
	assert.True(t, rt.IsInitialized(), "stopping the endpoint leaves the runtime to the jobs")
}

func TestStartCRIEndpoint_NoneConfigured(t *testing.T) {
	stop, err := startCRIEndpoint(&fleet.Config{}, newFleetServeLogger())
	require.NoError(t, err)
	stop()

	_, err = startCRIEndpoint(&fleet.Config{CRIEndpoint: "relative"}, newFleetServeLogger())
	assert.ErrorIs(t, err, fleet.ErrConfigInvalidCRIEndpoint)
}
