//go:build !integration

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

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestBuildQRDBConfig_RaftLogSettingsReachTheNode proves that each Raft log
// setting of a cluster node is in the node's configuration with the value and
// the unit it was given, that no other log setting changes with it, and that a
// setting left empty stays empty, which keeps the node's own default.
func TestBuildQRDBConfig_RaftLogSettingsReachTheNode(t *testing.T) {
	type logSettings struct{ snapshotEntries, compactionOverhead, maxInMemLogSize uint64 }
	tests := []struct {
		key  string
		want logSettings
	}{
		{"raft.snapshot_entries", logSettings{snapshotEntries: 1234}},
		{"raft.compaction_overhead", logSettings{compactionOverhead: 567}},
		{"raft.max_in_mem_log_size", logSettings{maxInMemLogSize: 32 << 20}},
		{"none", logSettings{}},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			cfg := &config.Config{Raft: config.DefaultRaftConfig()}
			cfg.Raft.SnapshotEntries = tt.want.snapshotEntries
			cfg.Raft.CompactionOverhead = tt.want.compactionOverhead
			cfg.Raft.MaxInMemLogSize = tt.want.maxInMemLogSize

			qcfg := mustBuildQRDBConfig(t, cfg, true)

			assert.Equal(t, tt.want, logSettings{
				snapshotEntries:    qcfg.Raft.SnapshotEntries,
				compactionOverhead: qcfg.Raft.CompactionOverhead,
				maxInMemLogSize:    qcfg.Raft.MaxInMemLogSize,
			})
		})
	}
}
