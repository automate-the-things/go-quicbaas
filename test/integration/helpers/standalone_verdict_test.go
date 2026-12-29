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

//go:build integration

package helpers

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
)

// standaloneProbe is one node's answer to the cluster status probe, as the
// cases of TestStandaloneVerdict state it.
type standaloneProbe struct {
	endpoint  string
	err       error // connect or status error; nil when the node answered
	hasLeader bool  // the answer named a leader
	members   int   // how many members the answer listed
}

// standaloneVerdict asks standaloneMode about the nodes' answers: a probe
// becomes the status it describes, with its first member the leader when it
// names one.
func standaloneVerdict(probes []standaloneProbe) (bool, error) {
	names := make([]string, len(probes))
	for i, p := range probes {
		names[i] = p.endpoint
	}
	return standaloneMode(names, func(i int) (*cluster.ClusterStatus, error) {
		p := probes[i]
		if p.err != nil {
			return nil, p.err
		}
		leader := -1
		if p.hasLeader {
			leader = 0
		}
		return &cluster.ClusterStatus{Members: members(p.members, leader)}, nil
	})
}

func TestStandaloneVerdict(t *testing.T) {
	errRefused := errors.New("connection refused")
	errTimeout := errors.New("deadline exceeded")
	errStatus := errors.New("status unavailable")

	tests := []struct {
		name       string
		probes     []standaloneProbe
		standalone bool
		wantErr    bool
		errParts   []string // texts the error must contain
		causes     []error  // causes errors.Is must find
	}{
		{
			name:   "one node names a leader",
			probes: []standaloneProbe{{endpoint: "n1:9000", hasLeader: true, members: 3}},
		},
		{
			name: "an unreachable node and a node that names a leader",
			probes: []standaloneProbe{
				{endpoint: "n1:9000", err: errRefused},
				{endpoint: "n2:9000", hasLeader: true, members: 3},
			},
		},
		{
			name: "every node answers with one member and no leader",
			probes: []standaloneProbe{
				{endpoint: "n1:9000", members: 1},
				{endpoint: "n2:9000", members: 1},
				{endpoint: "n3:9000", members: 1},
			},
			standalone: true,
		},
		{
			name: "an unreachable node and a node with one member and no leader",
			probes: []standaloneProbe{
				{endpoint: "n1:9000", err: errRefused},
				{endpoint: "n2:9000", members: 1},
			},
			standalone: true,
		},
		{
			name: "the only node that answers lists three members and no leader",
			probes: []standaloneProbe{
				{endpoint: "n1:9000", err: errRefused},
				{endpoint: "n2:9000", members: 3},
				{endpoint: "n3:9000", err: errTimeout},
			},
			wantErr:  true,
			errParts: []string{"n2:9000", "3 members but no leader"},
		},
		{
			name: "every node lists three members and no leader",
			probes: []standaloneProbe{
				{endpoint: "n1:9000", members: 3},
				{endpoint: "n2:9000", members: 3},
				{endpoint: "n3:9000", members: 3},
			},
			wantErr: true,
		},
		{
			name: "no node answers",
			probes: []standaloneProbe{
				{endpoint: "n1:9000", err: errRefused},
				{endpoint: "n2:9000", err: errTimeout},
				{endpoint: "n3:9000", err: errStatus},
			},
			wantErr: true,
			errParts: []string{
				"n1:9000", "n2:9000", "n3:9000",
				errRefused.Error(), errTimeout.Error(), errStatus.Error(),
			},
			causes: []error{errRefused, errTimeout, errStatus},
		},
		{
			name:    "no probes",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			standalone, err := standaloneVerdict(tt.probes)
			assert.Equal(t, tt.standalone, standalone)
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, part := range tt.errParts {
				assert.ErrorContains(t, err, part)
			}
			for _, cause := range tt.causes {
				assert.ErrorIs(t, err, cause)
			}
		})
	}
}
