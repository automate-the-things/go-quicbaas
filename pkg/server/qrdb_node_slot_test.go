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

//go:build !integration

package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// TestNodeSlot_RefusesASecondHolder pins the slot's claim/release contract:
// one holder at a time, re-claim by the holder is fine, and only the holder
// can release it.
func TestNodeSlot_RefusesASecondHolder(t *testing.T) {
	slot := &nodeSlot{}
	a, b := &Server{}, &Server{}

	require.NoError(t, slot.claim(a))
	require.NoError(t, slot.claim(a), "the holder may claim again")

	var running *EmbeddedNodeRunningError
	require.True(t, errors.As(slot.claim(b), &running), "a second Server is refused")

	slot.release(b)
	require.True(t, errors.As(slot.claim(b), &running), "release by a non-holder leaves the holder in place")

	slot.release(a)
	require.NoError(t, slot.claim(b), "the slot is free once the holder releases it")

	unbounded := &nodeSlot{unbounded: true}
	require.NoError(t, unbounded.claim(a))
	require.NoError(t, unbounded.claim(b))
}

// TestInitStandaloneQRDBNode_RefusesASecondNodeInTheProcess proves that with
// a real slot in force a second Server cannot build an embedded node while
// the first runs, and can once the first stops.
func TestInitStandaloneQRDBNode_RefusesASecondNodeInTheProcess(t *testing.T) {
	useRealNodeSlot(t)

	srvA := withTempServer(t)
	require.NoError(t, srvA.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srvA.stopQRDBNode() })

	srvB := withTempServer(t)
	err := srvB.initStandaloneQRDBNode()
	var running *EmbeddedNodeRunningError
	require.True(t, errors.As(err, &running), "second node must be refused, got %v", err)
	require.Nil(t, srvB.getQRDBNode())

	shutdownSlotHolder(t, srvA)

	require.NoError(t, srvB.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srvB.stopQRDBNode() })
}

// TestInitClusteredQRDBNode_RefusesASecondNodeInTheProcess proves that with
// a real slot in force a second clustered Server cannot build a node while
// the first runs, and can once the first stops.
func TestInitClusteredQRDBNode_RefusesASecondNodeInTheProcess(t *testing.T) {
	useRealNodeSlot(t)

	a := newSlotClusterServer(t)
	require.NoError(t, a.initClusteredQRDBNode())
	t.Cleanup(func() { _ = a.stopQRDBNode() })

	b := newSlotClusterServer(t)
	requireNodeRunning(t, b.initClusteredQRDBNode())
	require.Nil(t, b.getQRDBNode())

	shutdownSlotHolder(t, a)

	require.NoError(t, b.initClusteredQRDBNode())
	t.Cleanup(func() { _ = b.stopQRDBNode() })
}

// TestEmbeddedNode_RefusedAcrossModes proves the slot is one per process
// whatever the mode: a standalone holder refuses a clustered builder and a
// clustered holder refuses a standalone builder.
func TestEmbeddedNode_RefusedAcrossModes(t *testing.T) {
	t.Run("standalone holds, clustered refused", func(t *testing.T) {
		useRealNodeSlot(t)

		a := withTempServer(t)
		require.NoError(t, a.initStandaloneQRDBNode())
		t.Cleanup(func() { _ = a.stopQRDBNode() })

		b := newSlotClusterServer(t)
		requireNodeRunning(t, b.initClusteredQRDBNode())
		require.Nil(t, b.getQRDBNode())

		shutdownSlotHolder(t, a)

		require.NoError(t, b.initClusteredQRDBNode())
		t.Cleanup(func() { _ = b.stopQRDBNode() })
	})

	t.Run("clustered holds, standalone refused", func(t *testing.T) {
		useRealNodeSlot(t)

		a := newSlotClusterServer(t)
		require.NoError(t, a.initClusteredQRDBNode())
		t.Cleanup(func() { _ = a.stopQRDBNode() })

		b := withTempServer(t)
		requireNodeRunning(t, b.initStandaloneQRDBNode())
		require.Nil(t, b.getQRDBNode())

		shutdownSlotHolder(t, a)

		require.NoError(t, b.initStandaloneQRDBNode())
		t.Cleanup(func() { _ = b.stopQRDBNode() })
	})
}

// TestEmbeddedNode_FailedConstructionReleasesTheSlot proves that a builder
// that fails after claiming the slot releases it, so a later Server in the
// same process can build its node.
func TestEmbeddedNode_FailedConstructionReleasesTheSlot(t *testing.T) {
	t.Run("standalone", func(t *testing.T) {
		slot := useRealNodeSlot(t)

		f := withTempServer(t)
		dataFile := filepath.Join(t.TempDir(), "datadir-as-file")
		require.NoError(t, os.WriteFile(dataFile, []byte("x"), 0o600))
		f.config.Storage.DataDir = dataFile

		err := f.initStandaloneQRDBNode()
		require.Error(t, err)
		require.ErrorAs(t, err, new(*QRDBNodeError))
		require.False(t, errors.As(err, new(*EmbeddedNodeRunningError)), "the build must fail past the claim, got %v", err)
		require.Nil(t, f.getQRDBNode())
		requireSlotFree(t, slot)

		g := withTempServer(t)
		require.NoError(t, g.initStandaloneQRDBNode())
		t.Cleanup(func() { _ = g.stopQRDBNode() })
		t.Cleanup(func() { _ = f.stopQRDBNode() })
	})

	t.Run("clustered", func(t *testing.T) {
		slot := useRealNodeSlot(t)

		f := newSlotClusterServer(t)
		f.config.Raft.JoinAddresses = []string{"=127.0.0.1:7000"}

		err := f.initClusteredQRDBNode()
		var nodeErr *QRDBNodeError
		require.ErrorAs(t, err, &nodeErr)
		require.Equal(t, "build cluster members", nodeErr.Stage)
		require.Nil(t, f.getQRDBNode())
		requireSlotFree(t, slot)

		g := newSlotClusterServer(t)
		require.NoError(t, g.initClusteredQRDBNode())
		t.Cleanup(func() { _ = g.stopQRDBNode() })
		t.Cleanup(func() { _ = f.stopQRDBNode() })
	})
}

// closeRecordingSeal is a seal strategy that records when it is closed and
// whether its Server still held the node slot at that moment.
type closeRecordingSeal struct {
	fakeTPM2Strategy
	slot        *nodeSlot
	owner       *Server
	closed      bool
	heldAtClose bool
}

func (c *closeRecordingSeal) Close() error {
	c.slot.mu.Lock()
	c.heldAtClose = c.slot.holder == c.owner
	c.slot.mu.Unlock()
	c.closed = true
	return nil
}

func TestEmbeddedNode_FailedConstructionClosesSealBeforeRelease(t *testing.T) {
	check := func(t *testing.T, slot *nodeSlot, f *Server, seal *closeRecordingSeal, err error) {
		t.Helper()
		require.Error(t, err)
		require.False(t, errors.As(err, new(*EmbeddedNodeRunningError)), "the build must fail past the claim, got %v", err)
		require.True(t, seal.closed, "a failed build must close the seal strategy it holds")
		require.True(t, seal.heldAtClose, "the seal strategy must be closed before the slot is released")
		require.Nil(t, f.sealStrategy)
		requireSlotFree(t, slot)
	}

	t.Run("standalone", func(t *testing.T) {
		slot := useRealNodeSlot(t)

		f := withTempServer(t)
		dataFile := filepath.Join(t.TempDir(), "datadir-as-file")
		require.NoError(t, os.WriteFile(dataFile, []byte("x"), 0o600))
		f.config.Storage.DataDir = dataFile
		seal := &closeRecordingSeal{slot: slot, owner: f}
		f.sealStrategy = seal

		err := f.initStandaloneQRDBNode()
		check(t, slot, f, seal, err)
		t.Cleanup(func() { _ = f.stopQRDBNode() })
	})

	t.Run("clustered", func(t *testing.T) {
		slot := useRealNodeSlot(t)

		f := newSlotClusterServer(t)
		f.config.Raft.JoinAddresses = []string{"=127.0.0.1:7000"}
		seal := &closeRecordingSeal{slot: slot, owner: f}
		f.sealStrategy = seal

		err := f.initClusteredQRDBNode()
		check(t, slot, f, seal, err)
		t.Cleanup(func() { _ = f.stopQRDBNode() })
	})
}

// TestEmbeddedNode_ShutdownBeforeStartClaimsNoSlot: a Server whose Shutdown
// has completed is refused by initialize with the closed state error and
// never claims the process's node slot.
func TestEmbeddedNode_ShutdownBeforeStartClaimsNoSlot(t *testing.T) {
	slot := useRealNodeSlot(t)

	srv := withTempServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx))

	err := srv.initialize()
	require.ErrorContains(t, err, "server is closed")
	require.Nil(t, srv.getQRDBNode())
	requireSlotFree(t, slot)
}

// TestEmbeddedNode_ShutdownClosesXKMSBeforeSlotRelease: Shutdown keeps the
// node slot through the close of the process-global XKMS service, so a
// successor cannot claim the slot while shared crypto is being torn down,
// and frees it once Shutdown returns.
func TestEmbeddedNode_ShutdownClosesXKMSBeforeSlotRelease(t *testing.T) {
	slot := useRealNodeSlot(t)

	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	srv.ownsXKMS = true

	called := false
	heldAtClose := false
	prev := closeXKMSFn
	closeXKMSFn = func() error {
		called = true
		slot.mu.Lock()
		heldAtClose = slot.holder == srv
		slot.mu.Unlock()
		return nil
	}
	t.Cleanup(func() { closeXKMSFn = prev })

	shutdownSlotHolder(t, srv)
	require.True(t, called, "Shutdown must close the XKMS service this server owns")
	require.True(t, heldAtClose, "the slot must still be held while XKMS closes")
	requireSlotFree(t, slot)
}

// useRealNodeSlot swaps a real, bounded slot in for the test and restores
// the previous one when the test ends.
func useRealNodeSlot(t *testing.T) *nodeSlot {
	t.Helper()
	slot := &nodeSlot{}
	prev := activeNodeSlot.Swap(slot)
	t.Cleanup(func() { activeNodeSlot.Store(prev) })
	return slot
}

// newSlotClusterServer returns a Server configured for a single-member,
// in-memory clustered node with its own data directory.
func newSlotClusterServer(t *testing.T) *Server {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	s := &Server{config: clusterTestConfig(), logger: log}
	s.config.Storage.Backend = config.StorageBackendMemory
	s.config.Storage.DataDir = t.TempDir()
	s.config.Raft.NodeID = 1
	return s
}

// requireNodeRunning asserts err is the guard's refusal at the claim stage.
func requireNodeRunning(t *testing.T, err error) {
	t.Helper()
	var running *EmbeddedNodeRunningError
	require.True(t, errors.As(err, &running), "want EmbeddedNodeRunningError, got %v", err)
	var nodeErr *QRDBNodeError
	require.ErrorAs(t, err, &nodeErr)
	require.Equal(t, "claim embedded node", nodeErr.Stage)
}

// requireSlotFree asserts no Server holds slot.
func requireSlotFree(t *testing.T, slot *nodeSlot) {
	t.Helper()
	slot.mu.Lock()
	holder := slot.holder
	slot.mu.Unlock()
	require.Nil(t, holder, "a failed build must release the slot")
}

// shutdownSlotHolder shuts s down the way the daemon does. Shutdown, not
// stopQRDBNode, frees the slot: it releases it as its last step.
func shutdownSlotHolder(t *testing.T, s *Server) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, s.Shutdown(ctx))
}
