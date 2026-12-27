//go:build raft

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

package ha

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// mockRaftNode implements the RaftNode interface for testing.
type mockRaftNode struct {
	mu            sync.RWMutex
	leaders       map[uint64]uint64 // shardID -> leaderID
	nodeInfo      *interfaces.NodeHostInfo
	closed        bool
	addedNodes    map[uint64]map[uint64]string // shardID -> (nodeID -> address)
	removedNodes  map[uint64]map[uint64]bool   // shardID -> (nodeID -> removed)
	startedGroups map[uint64]bool
	stoppedGroups map[uint64]bool
	proposals     [][]byte
	reads         []interface{}
}

func newMockRaftNode() *mockRaftNode {
	return &mockRaftNode{
		leaders:       make(map[uint64]uint64),
		addedNodes:    make(map[uint64]map[uint64]string),
		removedNodes:  make(map[uint64]map[uint64]bool),
		startedGroups: make(map[uint64]bool),
		stoppedGroups: make(map[uint64]bool),
		proposals:     make([][]byte, 0),
		reads:         make([]interface{}, 0),
	}
}

func (m *mockRaftNode) GetLeaderID(shardID uint64) (uint64, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	leaderID, ok := m.leaders[shardID]
	if !ok {
		return 0, false, errors.Newf(errors.ErrNotFound, "mockRaftNode.GetLeaderID", "shard %d not found", shardID)
	}

	return leaderID, leaderID != 0, nil
}

func (m *mockRaftNode) GetShardRaftState(shardID uint64) (uint64, uint64, error) {
	return 0, 0, nil
}

func (m *mockRaftNode) setLeader(shardID, leaderID uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leaders[shardID] = leaderID
}

func (m *mockRaftNode) SyncPropose(ctx context.Context, shardID uint64, data []byte) (interfaces.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return interfaces.Result{}, errors.Internal("mockRaftNode.SyncPropose", "node is closed")
	}

	m.proposals = append(m.proposals, data)
	return interfaces.Result{}, nil
}

func (m *mockRaftNode) SyncRead(ctx context.Context, shardID uint64, query interface{}) (interface{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return nil, errors.Internal("mockRaftNode.SyncRead", "node is closed")
	}

	m.reads = append(m.reads, query)
	return query, nil
}

func (m *mockRaftNode) GetNodeHostInfo(_ interfaces.NodeHostInfoOption) *interfaces.NodeHostInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.nodeInfo
}

func (m *mockRaftNode) RequestAddNode(_ context.Context, shardID, nodeID uint64, address string, _ uint64) (interfaces.RequestState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.addedNodes[shardID] == nil {
		m.addedNodes[shardID] = make(map[uint64]string)
	}
	m.addedNodes[shardID][nodeID] = address
	return nil, nil
}

func (m *mockRaftNode) RequestRemoveNode(_ context.Context, shardID, nodeID uint64, _ uint64) (interfaces.RequestState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.removedNodes[shardID] == nil {
		m.removedNodes[shardID] = make(map[uint64]bool)
	}
	m.removedNodes[shardID][nodeID] = true
	return nil, nil
}

func (m *mockRaftNode) StartShard(_ map[uint64]string, _ bool, _ interfaces.CreateFunc, cfg interfaces.ShardConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.startedGroups[cfg.ShardID] = true
	return nil
}

func (m *mockRaftNode) StopShard(shardID uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stoppedGroups[shardID] = true
	return nil
}

func (m *mockRaftNode) ReadWithConsistency(ctx context.Context, shardID uint64, query interface{}, opts interfaces.ReadOptions) (interface{}, error) {
	return m.SyncRead(ctx, shardID, query)
}

func (m *mockRaftNode) ID() string          { return "mock-ha" }
func (m *mockRaftNode) RaftAddress() string { return "" }
func (m *mockRaftNode) ShardCount() int     { return 0 }
func (m *mockRaftNode) HealthCheck() *interfaces.HealthStatus {
	return &interfaces.HealthStatus{Status: "ok"}
}
func (m *mockRaftNode) Drain() error     { return nil }
func (m *mockRaftNode) IsDraining() bool { return false }

func (m *mockRaftNode) ProposeWithMode(ctx context.Context, shardID uint64, data []byte, _ interfaces.WriteMode) (interfaces.Result, error) {
	return m.SyncPropose(ctx, shardID, data)
}

func (m *mockRaftNode) StaleRead(ctx context.Context, shardID uint64, query interface{}) (interface{}, error) {
	return m.SyncRead(ctx, shardID, query)
}

func (m *mockRaftNode) RequestSnapshot(_ context.Context, _ uint64) (interfaces.RequestState, error) {
	return nil, nil
}

func (m *mockRaftNode) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.closed = true
	return nil
}

// mockLogger implements the Logger interface for testing.
// The mutex is a pointer so it can be shared across derived loggers
// created by WithField, WithFields, and WithError to prevent data races.
type mockLogger struct {
	mu     *sync.Mutex
	logs   []string
	fields map[string]interface{}
	errors []error
}

func newMockLogger() *mockLogger {
	return &mockLogger{
		mu:     &sync.Mutex{},
		logs:   make([]string, 0),
		fields: make(map[string]interface{}),
		errors: make([]error, 0),
	}
}

func (m *mockLogger) Debug(msg string, args ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, fmt.Sprintf("DEBUG: %s", msg))
}

func (m *mockLogger) Debugf(format string, args ...interface{}) {
	m.Debug(fmt.Sprintf(format, args...))
}

func (m *mockLogger) Info(msg string, args ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, fmt.Sprintf("INFO: %s", msg))
}

func (m *mockLogger) Infof(format string, args ...interface{}) {
	m.Info(fmt.Sprintf(format, args...))
}

func (m *mockLogger) Warn(msg string, args ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, fmt.Sprintf("WARN: %s", msg))
}

func (m *mockLogger) Warnf(format string, args ...interface{}) {
	m.Warn(fmt.Sprintf(format, args...))
}

func (m *mockLogger) Error(msg string, args ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, fmt.Sprintf("ERROR: %s", msg))
}

func (m *mockLogger) Errorf(format string, args ...interface{}) {
	m.Error(fmt.Sprintf(format, args...))
}

func (m *mockLogger) Fatal(msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, fmt.Sprintf("FATAL: %s", msg))
}

func (m *mockLogger) Fatalf(format string, args ...interface{}) {
	m.Fatal(fmt.Sprintf(format, args...))
}

func (m *mockLogger) WithField(key string, value interface{}) interfaces.Logger {
	m.mu.Lock()
	defer m.mu.Unlock()
	newLogger := &mockLogger{
		mu:     m.mu,
		logs:   m.logs,
		fields: make(map[string]interface{}),
		errors: m.errors,
	}
	for k, v := range m.fields {
		newLogger.fields[k] = v
	}
	newLogger.fields[key] = value
	return newLogger
}

func (m *mockLogger) WithFields(fields map[string]interface{}) interfaces.Logger {
	m.mu.Lock()
	defer m.mu.Unlock()
	newLogger := &mockLogger{
		mu:     m.mu,
		logs:   m.logs,
		fields: make(map[string]interface{}),
		errors: m.errors,
	}
	for k, v := range m.fields {
		newLogger.fields[k] = v
	}
	for k, v := range fields {
		newLogger.fields[k] = v
	}
	return newLogger
}

func (m *mockLogger) WithError(err error) interfaces.Logger {
	m.mu.Lock()
	defer m.mu.Unlock()
	newLogger := &mockLogger{
		mu:     m.mu,
		logs:   m.logs,
		fields: make(map[string]interface{}),
		errors: append([]error{}, m.errors...),
	}
	for k, v := range m.fields {
		newLogger.fields[k] = v
	}
	newLogger.errors = append(newLogger.errors, err)
	return newLogger
}

// TestNewMultiDCManager tests the constructor with various configurations.
func TestNewMultiDCManager(t *testing.T) {
	tests := []struct {
		name        string
		raftNode    interfaces.RaftNode
		config      *MultiDCConfig
		logger      interfaces.Logger
		expectError bool
		errorCode   errors.ErrorCode
	}{
		{
			name:     "valid configuration",
			raftNode: newMockRaftNode(),
			config: &MultiDCConfig{
				LocalDC: "dc1",
				RemoteDCs: map[string]*RemoteDCConfig{
					"dc2": {
						Name:           "dc2",
						Addresses:      []string{"dc2-node1:8001", "dc2-node2:8001"},
						Priority:       100,
						ReadPreference: ReadPreferLocal,
					},
				},
				ReplicationMode:     ReplicationAsync,
				ConsistencyModel:    ConsistencyEventual,
				LatencyThreshold:    100,
				HealthCheckInterval: 30 * time.Second,
				SyncTimeout:         10 * time.Second,
			},
			logger:      newMockLogger(),
			expectError: false,
		},
		{
			name:     "config with defaults",
			raftNode: newMockRaftNode(),
			config: &MultiDCConfig{
				LocalDC: "dc1",
			},
			logger:      newMockLogger(),
			expectError: false,
		},
		{
			name:        "nil raft node",
			raftNode:    nil,
			config:      &MultiDCConfig{},
			logger:      newMockLogger(),
			expectError: true,
			errorCode:   errors.ErrInvalidInput,
		},
		{
			name:        "nil config",
			raftNode:    newMockRaftNode(),
			config:      nil,
			logger:      newMockLogger(),
			expectError: true,
			errorCode:   errors.ErrInvalidInput,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mdm, err := NewMultiDCManager(tt.raftNode, tt.config, tt.logger)

			if tt.expectError {
				require.Error(t, err)
				qbErr, ok := err.(*errors.QBError)
				require.True(t, ok, "expected QBError")
				assert.Equal(t, tt.errorCode, qbErr.Code)
				assert.Nil(t, mdm)
			} else {
				require.NoError(t, err)
				require.NotNil(t, mdm)

				// Verify defaults are applied
				assert.Equal(t, ReplicationAsync, mdm.config.ReplicationMode)
				assert.Equal(t, ConsistencyEventual, mdm.config.ConsistencyModel)
				assert.Equal(t, int64(100), mdm.config.LatencyThreshold)
				assert.Equal(t, 30*time.Second, mdm.config.HealthCheckInterval)
				assert.Equal(t, 10*time.Second, mdm.config.SyncTimeout)

				// Verify initialization
				assert.NotNil(t, mdm.datacenters)
				assert.NotNil(t, mdm.metrics)
			}
		})
	}
}

// TestMultiDCManager_StartStop tests lifecycle management.
func TestMultiDCManager_StartStop(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC:             "dc1",
		HealthCheckInterval: 100 * time.Millisecond,
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {
				Name:      "dc2",
				Addresses: []string{"dc2-node1:8001"},
				Priority:  100,
			},
		},
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	// Test Start
	err = mdm.Start()
	require.NoError(t, err)
	assert.True(t, mdm.replicationActive)

	// Give it a moment to start
	time.Sleep(50 * time.Millisecond)

	// Test Stop
	err = mdm.Stop()
	require.NoError(t, err)
	assert.False(t, mdm.replicationActive)

	// Test double stop (should be idempotent)
	err = mdm.Stop()
	require.NoError(t, err)
}

// TestMultiDCManager_RouteRead tests read routing logic.
func TestMultiDCManager_RouteRead(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {
				Name:      "dc2",
				Addresses: []string{"dc2-node1:8001"},
				Priority:  100,
			},
			"dc3": {
				Name:      "dc3",
				Addresses: []string{"dc3-node1:8001"},
				Priority:  50,
			},
		},
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	ctx := context.Background()

	tests := []struct {
		name       string
		preference ReadPreference
		expectDC   string
	}{
		{
			name:       "prefer local",
			preference: ReadPreferLocal,
			expectDC:   "dc1",
		},
		{
			name:       "prefer_nearest",
			preference: ReadPreferNearest,
			expectDC:   "dc1", // Local DC initially (0 latency)
		},
		{
			name:       "prefer primary",
			preference: ReadPreferPrimary,
			expectDC:   "dc2", // dc2 has higher priority
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dc, err := mdm.RouteRead(ctx, tt.preference)
			require.NoError(t, err)
			assert.Equal(t, tt.expectDC, dc)
		})
	}
}

// TestMultiDCManager_FindNearestDC tests nearest datacenter selection.
func TestMultiDCManager_FindNearestDC(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {
				Name:      "dc2",
				Addresses: []string{"dc2-node1:8001"},
			},
		},
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	// Set different latencies - dc2 has 50ms latency
	mdm.datacentersMu.Lock()
	mdm.datacenters["dc2"].Latency = 50 * time.Millisecond
	mdm.datacenters["dc2"].Healthy = true
	mdm.datacentersMu.Unlock()

	dc, err := mdm.findNearestDC()
	require.NoError(t, err)
	// Should prefer local DC (0 latency) over dc2 (50ms latency)
	assert.Equal(t, "dc1", dc)
}

// TestMultiDCManager_FindPrimaryDC tests primary datacenter selection.
func TestMultiDCManager_FindPrimaryDC(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {
				Name:     "dc2",
				Priority: 100,
			},
			"dc3": {
				Name:     "dc3",
				Priority: 200,
			},
		},
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	// Mark dc3 as healthy
	mdm.datacentersMu.Lock()
	mdm.datacenters["dc3"].Healthy = true
	mdm.datacentersMu.Unlock()

	dc, err := mdm.findPrimaryDC()
	require.NoError(t, err)
	assert.Equal(t, "dc3", dc) // dc3 has highest priority
}

// TestMultiDCManager_ReplicateToRemoteDC tests cross-DC replication.
func TestMultiDCManager_ReplicateToRemoteDC(t *testing.T) {
	tests := []struct {
		name            string
		targetDC        string
		replicationMode ReplicationMode
		dcHealthy       bool
		expectError     bool
		errorCode       errors.ErrorCode
	}{
		{
			name:            "sync replication to healthy DC",
			targetDC:        "dc2",
			replicationMode: ReplicationSync,
			dcHealthy:       true,
			expectError:     false,
		},
		{
			name:            "async replication to healthy DC",
			targetDC:        "dc2",
			replicationMode: ReplicationAsync,
			dcHealthy:       true,
			expectError:     false,
		},
		{
			name:            "replication to non-existent DC",
			targetDC:        "dc999",
			replicationMode: ReplicationSync,
			dcHealthy:       true,
			expectError:     true,
			errorCode:       errors.ErrNotFound,
		},
		{
			name:            "replication to unhealthy DC",
			targetDC:        "dc2",
			replicationMode: ReplicationSync,
			dcHealthy:       false,
			expectError:     true,
			errorCode:       errors.ErrUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockRaft := newMockRaftNode()
			mockRaft.setLeader(1, 1)

			config := &MultiDCConfig{
				LocalDC: "dc1",
				RemoteDCs: map[string]*RemoteDCConfig{
					"dc2": {
						Name: "dc2",
					},
				},
				ReplicationMode: tt.replicationMode,
				SyncTimeout:     1 * time.Second,
			}

			mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
			require.NoError(t, err)

			// Set DC health
			if dc, exists := mdm.datacenters[tt.targetDC]; exists {
				mdm.datacentersMu.Lock()
				dc.Healthy = tt.dcHealthy
				mdm.datacentersMu.Unlock()
			}

			ctx := context.Background()
			err = mdm.ReplicateToRemoteDC(ctx, tt.targetDC, "test-key", []byte("test-value"))

			if tt.expectError {
				require.Error(t, err)
				qbErr, ok := err.(*errors.QBError)
				require.True(t, ok)
				assert.Equal(t, tt.errorCode, qbErr.Code)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestMultiDCManager_SyncReplicate tests synchronous replication.
func TestMultiDCManager_SyncReplicate(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC:     "dc1",
		SyncTimeout: 1 * time.Second,
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	ctx := context.Background()
	err = mdm.syncReplicate(ctx, "dc2", "test-key", []byte("test-value"))
	require.NoError(t, err)
}

// TestMultiDCManager_AsyncReplicate tests asynchronous replication.
func TestMultiDCManager_AsyncReplicate(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	ctx := context.Background()
	err = mdm.asyncReplicate(ctx, "dc2", "test-key", []byte("test-value"))
	require.NoError(t, err)
}

// TestMultiDCManager_HandleDCFailure tests datacenter failure handling.
func TestMultiDCManager_HandleDCFailure(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {
				Name:     "dc2",
				Priority: 100,
			},
			"dc3": {
				Name:     "dc3",
				Priority: 200,
			},
		},
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	// Mark dc3 as healthy
	mdm.datacentersMu.Lock()
	mdm.datacenters["dc3"].Healthy = true
	mdm.datacentersMu.Unlock()

	ctx := context.Background()
	err = mdm.HandleDCFailure(ctx, "dc2")
	require.NoError(t, err)
}

// TestMultiDCManager_GetStatus tests status reporting.
func TestMultiDCManager_GetStatus(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {
				Name: "dc2",
			},
			"dc3": {
				Name: "dc3",
			},
		},
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	// Mark dc2 as unhealthy
	mdm.datacentersMu.Lock()
	mdm.datacenters["dc2"].Healthy = false
	mdm.datacentersMu.Unlock()

	// Start replication
	err = mdm.Start()
	require.NoError(t, err)

	status := mdm.GetStatus()
	assert.Equal(t, "dc1", status.LocalDC)
	assert.True(t, status.ReplicationActive)
	assert.Contains(t, status.UnhealthyDCs, "dc2")
	assert.NotNil(t, status.ReplicationLag)

	err = mdm.Stop()
	require.NoError(t, err)
}

// TestMultiDCManager_GetDatacenterInfo tests datacenter info retrieval.
func TestMultiDCManager_GetDatacenterInfo(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {
				Name:     "dc2",
				Priority: 100,
			},
		},
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	t.Run("existing datacenter", func(t *testing.T) {
		dc, err := mdm.GetDatacenterInfo("dc2")
		require.NoError(t, err)
		assert.Equal(t, "dc2", dc.Name)
		assert.Equal(t, 100, dc.Priority)
	})

	t.Run("non-existent datacenter", func(t *testing.T) {
		_, err := mdm.GetDatacenterInfo("dc999")
		require.Error(t, err)
		qbErr, ok := err.(*errors.QBError)
		require.True(t, ok)
		assert.Equal(t, errors.ErrNotFound, qbErr.Code)
	})
}

// TestMultiDCManager_CheckDatacenterHealth tests health checking.
func TestMultiDCManager_CheckDatacenterHealth(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {
				Name: "dc2",
			},
		},
		LatencyThreshold: 100,
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	mdm.checkDatacenterHealth()

	// Verify health was checked
	mdm.datacentersMu.RLock()
	dc := mdm.datacenters["dc2"]
	mdm.datacentersMu.RUnlock()

	assert.NotZero(t, dc.LastCheck)
}

// TestMultiDCManager_CheckDC tests individual DC health check.
func TestMultiDCManager_CheckDC(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC:          "dc1",
		LatencyThreshold: 100,
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	dc := &Datacenter{
		Name:    "dc2",
		Healthy: true,
	}

	healthy, latency := mdm.checkDC(dc)
	assert.True(t, healthy)
	assert.Greater(t, latency, time.Duration(0))
}

// TestMultiDCManager_ConcurrentReplication tests concurrent replication operations.
func TestMultiDCManager_ConcurrentReplication(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {
				Name: "dc2",
			},
			"dc3": {
				Name: "dc3",
			},
		},
		ReplicationMode: ReplicationAsync,
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	// Mark DCs as healthy
	mdm.datacentersMu.Lock()
	mdm.datacenters["dc2"].Healthy = true
	mdm.datacenters["dc3"].Healthy = true
	mdm.datacentersMu.Unlock()

	var wg sync.WaitGroup
	numGoroutines := 50

	ctx := context.Background()

	// Concurrent replications
	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			targetDC := "dc2"
			if id%2 == 0 {
				targetDC = "dc3"
			}
			_ = mdm.ReplicateToRemoteDC(ctx, targetDC, "key", []byte("value"))
		}(i)
	}
	wg.Wait()

	// No panic means thread safety is working
}

// TestMultiDCManager_ConcurrentStatusChecks tests concurrent status operations.
func TestMultiDCManager_ConcurrentStatusChecks(t *testing.T) {
	mockRaft := newMockRaftNode()
	mockRaft.setLeader(1, 1)

	config := &MultiDCConfig{
		LocalDC: "dc1",
		RemoteDCs: map[string]*RemoteDCConfig{
			"dc2": {Name: "dc2"},
		},
	}

	mdm, err := NewMultiDCManager(mockRaft, config, newMockLogger())
	require.NoError(t, err)

	var wg sync.WaitGroup
	numGoroutines := 50

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = mdm.GetStatus()
		}()
	}

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = mdm.GetDatacenterInfo("dc2")
		}()
	}

	wg.Wait()

	// No panic means thread safety is working
}
