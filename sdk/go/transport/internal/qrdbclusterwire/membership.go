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

// Package qrdbclusterwire holds the membership logic the REST and MCP
// cluster clients share. Each transport supplies the four go-qrdb control
// plane calls (Peers, GetShardState, AddMember, RemoveMember) over its own
// authenticated session; this package turns them into the
// qrdbcluster.Membership surface the way go-qrdb's ClusterClient does.
package qrdbclusterwire

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
)

// PollInterval is how often WatchMembership re-reads the membership, the
// interval go-qrdb's ClusterClient polls at.
const PollInterval = 2 * time.Second

// Backend is the go-qrdb control plane one transport reaches.
type Backend interface {
	Peers(ctx context.Context) (*qrdbtransport.PeersResponse, error)
	ShardState(ctx context.Context, shardID uint64) (*qrdbtransport.ShardStateResponse, error)
	AddMember(ctx context.Context, shardID, replicaID uint64, raftAddr, identity string) error
	RemoveMember(ctx context.Context, shardID, replicaID uint64) error
}

// Membership implements qrdbcluster.Membership on a Backend.
//
// Members carry no APIEndpoints: the endpoint registry go-qrdb's
// ClusterClient joins in is not served over REST or MCP. LeaderEndpoint
// therefore answers LeaderEndpointUnknownError for an elected leader, the
// result go-qrdb gives for a replica that advertises nothing.
type Membership struct {
	B            Backend
	pollInterval time.Duration
}

var _ qrdbcluster.Membership = (*Membership)(nil)

// New returns the membership surface of b.
func New(b Backend) *Membership { return &Membership{B: b, pollInterval: PollInterval} }

// Members returns the replicas of the shard, or ShardNotFoundError when the
// node's view has no such shard.
func (m *Membership) Members(ctx context.Context, shardID uint64) ([]qrdbcluster.Member, error) {
	resp, err := m.B.Peers(ctx)
	if err != nil {
		return nil, err
	}
	for _, sp := range resp.Shards {
		if sp.ShardID != shardID {
			continue
		}
		members := make([]qrdbcluster.Member, len(sp.Peers))
		for i, p := range sp.Peers {
			members[i] = qrdbcluster.Member{ReplicaID: p.ReplicaID, Address: p.Address, IsLeader: p.IsLeader}
		}
		return members, nil
	}
	return nil, &qrdbcluster.ShardNotFoundError{ShardID: shardID}
}

// Leader returns the shard's leader replica, if it has one.
func (m *Membership) Leader(ctx context.Context, shardID uint64) (uint64, bool, error) {
	st, err := m.B.ShardState(ctx, shardID)
	if err != nil {
		return 0, false, err
	}
	return st.LeaderID, st.HasLeader, nil
}

// LeaderEndpoint returns the address the shard's leader serves p on. It
// answers NoLeaderError when the shard has no leader and
// LeaderEndpointUnknownError when the leader advertises no address for p.
func (m *Membership) LeaderEndpoint(ctx context.Context, shardID uint64, p qrdbcluster.APIProtocol) (string, error) {
	if !p.Valid() {
		return "", errors.New(errors.CodeInvalidInput, "qrdbcluster.LeaderEndpoint", "unknown API protocol "+string(p))
	}
	members, err := m.Members(ctx, shardID)
	if err != nil {
		return "", err
	}
	for _, mem := range members {
		if !mem.IsLeader {
			continue
		}
		addr, ok := mem.APIEndpoint(p)
		if !ok {
			return "", &qrdbcluster.LeaderEndpointUnknownError{ShardID: shardID, ReplicaID: mem.ReplicaID, Protocol: p}
		}
		return addr, nil
	}
	return "", &qrdbcluster.NoLeaderError{ShardID: shardID}
}

// AddReplica adds a replica to the shard.
func (m *Membership) AddReplica(ctx context.Context, shardID, replicaID uint64, raftAddr, identity string) error {
	return m.B.AddMember(ctx, shardID, replicaID, raftAddr, identity)
}

// RemoveReplica removes a replica from the shard.
func (m *Membership) RemoveReplica(ctx context.Context, shardID, replicaID uint64) error {
	return m.B.RemoveMember(ctx, shardID, replicaID)
}

// WatchMembership emits the shard's membership now and again whenever its
// replicas or leader change, polling until ctx is done; the channel is then
// closed. An unknown shard or a failed first read is returned at once. A
// failed later poll is skipped and retried on the next tick, as go-qrdb's
// ClusterClient does.
func (m *Membership) WatchMembership(ctx context.Context, shardID uint64) (<-chan qrdbcluster.MembershipEvent, error) {
	initial, err := m.Members(ctx, shardID)
	if err != nil {
		return nil, err
	}
	out := make(chan qrdbcluster.MembershipEvent, 1)
	prev, prevLeader := byReplica(initial), leaderOf(initial)
	out <- qrdbcluster.MembershipEvent{ShardID: shardID, Members: initial, LeaderID: prevLeader, Added: initial}
	go func() {
		defer close(out)
		ticker := time.NewTicker(m.pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			current, err := m.Members(ctx, shardID)
			if err != nil {
				continue
			}
			cur, curLeader := byReplica(current), leaderOf(current)
			added, removed := missingFrom(current, prev), missingFrom(membersOf(prev), cur)
			if len(added) == 0 && len(removed) == 0 && curLeader == prevLeader {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case out <- qrdbcluster.MembershipEvent{
				ShardID: shardID, Members: current, LeaderID: curLeader,
				Added: added, Removed: removed, LeaderChanged: curLeader != prevLeader,
			}:
			}
			prev, prevLeader = cur, curLeader
		}
	}()
	return out, nil
}

func byReplica(members []qrdbcluster.Member) map[uint64]qrdbcluster.Member {
	set := make(map[uint64]qrdbcluster.Member, len(members))
	for _, mem := range members {
		set[mem.ReplicaID] = mem
	}
	return set
}

func membersOf(set map[uint64]qrdbcluster.Member) []qrdbcluster.Member {
	out := make([]qrdbcluster.Member, 0, len(set))
	for _, mem := range set {
		out = append(out, mem)
	}
	return out
}

func missingFrom(members []qrdbcluster.Member, set map[uint64]qrdbcluster.Member) []qrdbcluster.Member {
	var out []qrdbcluster.Member
	for _, mem := range members {
		if _, ok := set[mem.ReplicaID]; !ok {
			out = append(out, mem)
		}
	}
	return out
}

func leaderOf(members []qrdbcluster.Member) uint64 {
	for _, mem := range members {
		if mem.IsLeader {
			return mem.ReplicaID
		}
	}
	return 0
}

// DecodeReply decodes a reply body into v. An empty, null or unreadable body
// is an error naming what returned it: "no answer" must never read as an
// empty membership or plan. Integers decode straight into their uint64
// fields, so an ID above 2^53 is exact.
func DecodeReply(component, what string, body []byte, v any) error {
	if trimmed := bytes.TrimSpace(body); len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errors.New(errors.CodeInternal, component, what+" returned an empty reply")
	}
	if err := json.Unmarshal(body, v); err != nil {
		return errors.Wrap(err, errors.CodeInternal, component, what+" returned an unreadable reply")
	}
	return nil
}

// NotSucceeded is the error for a membership change whose reply does not
// report success. It carries the server's message.
func NotSucceeded(component, what, message string) error {
	if message == "" {
		message = "(no message)"
	}
	return errors.New(errors.CodeInternal, component, what+" did not report success: "+message)
}
