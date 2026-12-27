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

//go:build integration

package helpers

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// nodeStatusTimeout bounds one node's Cluster().Status call in FindLeader, so
// a node that does not answer cannot use up the time of the nodes after it.
// A caller polling FindLeader gives each poll this bound times the number
// of nodes.
const nodeStatusTimeout = 5 * time.Second

// ClusterBuilder provides a fluent API for building test cluster configurations.
type ClusterBuilder struct {
	// authToken, when set, is the bearer every node client sends in place
	// of the one bearerSource supplies.
	authToken string
	// bearerSource supplies the bearer Build sends when authToken is unset.
	bearerSource func(ctx context.Context) (string, error)
	// statusBearerSource supplies the bearer of the clients that read the
	// cluster status, whatever authToken is.
	statusBearerSource func(ctx context.Context) (string, error)
	endpoints          []string
	timeout            time.Duration
	retries            int
	retryBackoff       time.Duration
	healthTimeout      time.Duration
	healthInterval     time.Duration
}

// NewClusterBuilder creates a new ClusterBuilder with default values. Its
// clients carry the tenant operator's bearer for the first REST endpoint's
// cluster unless WithAuthToken sets another. The cluster status needs
// admin:topology, which no tenant role opens, so a second client per node
// reads it as the system administrator.
func NewClusterBuilder() *ClusterBuilder {
	return &ClusterBuilder{
		bearerSource: func(ctx context.Context) (string, error) {
			return tenantOperatorAuth.bearer(ctx, GetRESTEndpoints()[0])
		},
		statusBearerSource: func(ctx context.Context) (string, error) {
			return systemAdminBearers.bearer(ctx, GetRESTEndpoints()[0])
		},
		endpoints:      GetClusterEndpoints(),
		timeout:        30 * time.Second,
		retries:        3,
		retryBackoff:   100 * time.Millisecond,
		healthTimeout:  180 * time.Second,
		healthInterval: 2 * time.Second,
	}
}

// WithEndpoints sets custom cluster endpoints.
func (cb *ClusterBuilder) WithEndpoints(endpoints []string) *ClusterBuilder {
	cb.endpoints = endpoints
	return cb
}

// WithTimeout sets the operation timeout.
func (cb *ClusterBuilder) WithTimeout(timeout time.Duration) *ClusterBuilder {
	cb.timeout = timeout
	return cb
}

// WithRetries sets the number of retry attempts.
func (cb *ClusterBuilder) WithRetries(retries int) *ClusterBuilder {
	cb.retries = retries
	return cb
}

// WithAuthToken has every node client send token as its bearer, overriding
// the tenant operator's bearer Build sends by default. The status clients keep
// the system administrator's.
func (cb *ClusterBuilder) WithAuthToken(token string) *ClusterBuilder {
	cb.authToken = token
	return cb
}

// TenantOperatorBearer returns the tenant operator's bearer for the first
// REST endpoint's cluster, or fails the test.
func TenantOperatorBearer(t *testing.T) string {
	t.Helper()
	return tenantOperatorAuth.mustBearer(t, GetRESTEndpoints()[0])
}

// WithHealthCheck sets health check parameters.
func (cb *ClusterBuilder) WithHealthCheck(timeout, interval time.Duration) *ClusterBuilder {
	cb.healthTimeout = timeout
	cb.healthInterval = interval
	return cb
}

// resolveAuthToken returns the bearer Build sends: the one WithAuthToken set,
// or else the one bearerSource supplies.
func (cb *ClusterBuilder) resolveAuthToken(ctx context.Context) (string, error) {
	if cb.authToken != "" {
		return cb.authToken, nil
	}
	token, err := cb.bearerSource(ctx)
	if err != nil {
		return "", fmt.Errorf("tenant operator bearer: %w", err)
	}
	return token, nil
}

// Build creates a TestCluster with the configured settings. Every node client
// carries the bearer resolveAuthToken returns, and every status client the one
// statusBearerSource supplies; if it cannot get either, Build fails before it
// connects to any node.
func (cb *ClusterBuilder) Build(ctx context.Context) (*TestCluster, error) {
	token, err := cb.resolveAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	statusToken, err := cb.statusBearerSource(ctx)
	if err != nil {
		return nil, fmt.Errorf("system administrator bearer: %w", err)
	}

	tc := &TestCluster{
		Endpoints:      cb.endpoints,
		Nodes:          make([]*TestNode, len(cb.endpoints)),
		Clients:        make([]quicbaas.Client, len(cb.endpoints)),
		StatusClients:  make([]quicbaas.Client, len(cb.endpoints)),
		Timeout:        cb.timeout,
		healthTimeout:  cb.healthTimeout,
		healthInterval: cb.healthInterval,
	}

	opts := []quicbaas.Option{quicbaas.WithAuthToken(token)}

	// Connect to all nodes
	for i, endpoint := range cb.endpoints {
		client, err := connectToNode(ctx, endpoint, cb.timeout, cb.retries, cb.retryBackoff, opts...)
		if err != nil {
			// Clean up any successful connections
			tc.Close()
			return nil, fmt.Errorf("failed to connect to node %d (%s): %w", i+1, endpoint, err)
		}

		tc.Clients[i] = client

		statusClient, err := connectToNode(ctx, endpoint, cb.timeout, cb.retries, cb.retryBackoff,
			quicbaas.WithAuthToken(statusToken))
		if err != nil {
			tc.Close()
			return nil, fmt.Errorf("failed to connect the status client to node %d (%s): %w", i+1, endpoint, err)
		}
		tc.StatusClients[i] = statusClient

		tc.Nodes[i] = &TestNode{
			ID:          uint64(i + 1),
			GRPCAddress: endpoint,
		}
	}

	return tc, nil
}

// TestCluster represents a cluster of QuicBaaS nodes for testing.
type TestCluster struct {
	Endpoints []string
	Nodes     []*TestNode
	Clients   []quicbaas.Client
	// StatusClients read the cluster status as the system administrator, one
	// per node.
	StatusClients  []quicbaas.Client
	Timeout        time.Duration
	healthTimeout  time.Duration
	healthInterval time.Duration
}

// TestNode represents a single node in a test cluster.
type TestNode struct {
	ID          uint64
	RaftAddress string
	GRPCAddress string
	HTTPAddress string
	IsLeader    bool
	IsHealthy   bool
	ShardLeader map[uint64]bool // ShardID -> is leader for this shard
}

// statusClient returns the client that reads node i's cluster status: its
// status client, or its node client in a cluster built without status clients.
func (tc *TestCluster) statusClient(i int) quicbaas.Client {
	if i < len(tc.StatusClients) && tc.StatusClients[i] != nil {
		return tc.StatusClients[i]
	}
	return tc.Clients[i]
}

// Close closes all connections in the cluster.
func (tc *TestCluster) Close() error {
	var firstErr error

	// Close all clients
	for i, client := range tc.Clients {
		if client != nil {
			if err := client.Close(); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("failed to close client %d: %w", i, err)
			}
		}
	}
	for i, client := range tc.StatusClients {
		if client != nil {
			if err := client.Close(); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("failed to close status client %d: %w", i, err)
			}
		}
	}

	return firstErr
}

// FindLeader returns the leader node and client.
// It queries Members from cluster status to find which node is the leader,
// then returns that node and its client.
func (tc *TestCluster) FindLeader(ctx context.Context) (*TestNode, quicbaas.Client, error) {
	var lastErr error
	// reasons records, for each node, why it did not name a leader, so the
	// final error says what each node answered instead of only "no leader".
	reasons := make([]string, 0, len(tc.Clients))
	for i := range tc.Clients {
		name := fmt.Sprintf("node%d", i+1)
		if i < len(tc.Nodes) && tc.Nodes[i] != nil {
			name = fmt.Sprintf("node%d", tc.Nodes[i].ID)
		}

		// Each node gets its own bound, so one that does not answer leaves
		// the rest of ctx to the nodes after it.
		nodeCtx, cancel := context.WithTimeout(ctx, nodeStatusTimeout)
		status, err := tc.statusClient(i).Cluster().Status(nodeCtx)
		cancel()
		if err != nil {
			// A refused status says nothing about the leader: the caller's
			// credential is wrong, and asking again will not change it.
			if sdkerrors.IsUnauthorized(err) || sdkerrors.IsForbidden(err) {
				return nil, nil, &ClusterStatusRefusedError{NodeID: tc.Nodes[i].ID, Endpoint: tc.Nodes[i].GRPCAddress, Cause: err}
			}
			lastErr = err
			reasons = append(reasons, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if status == nil {
			reasons = append(reasons, fmt.Sprintf("%s: nil status", name))
			continue
		}

		// Check Members for leader information
		leaderMarked := false
		for _, member := range status.Members {
			if !member.IsLeader {
				continue
			}
			leaderMarked = true
			// Parse member ID to uint64
			memberID, err := strconv.ParseUint(member.ID, 10, 64)
			if err != nil {
				reasons = append(reasons, fmt.Sprintf("%s: leader member ID %q: %v", name, member.ID, err))
				continue
			}

			// Find the matching node and client
			for j, n := range tc.Nodes {
				if n.ID == memberID {
					tc.Nodes[j].IsLeader = true
					return tc.Nodes[j], tc.Clients[j], nil
				}
			}
			reasons = append(reasons, fmt.Sprintf("%s: leader member %d is not a test node", name, memberID))
		}

		// Fallback: check if LeaderID is set directly on the response
		if status.LeaderID != "" {
			leaderID, err := strconv.ParseUint(status.LeaderID, 10, 64)
			if err != nil {
				reasons = append(reasons, fmt.Sprintf("%s: leader ID %q: %v", name, status.LeaderID, err))
				continue
			}
			for j, n := range tc.Nodes {
				if n.ID == leaderID {
					tc.Nodes[j].IsLeader = true
					return tc.Nodes[j], tc.Clients[j], nil
				}
			}
			reasons = append(reasons, fmt.Sprintf("%s: leader ID %d is not a test node", name, leaderID))
			continue
		}

		switch {
		case len(status.Members) == 0:
			reasons = append(reasons, fmt.Sprintf("%s: no members", name))
		case !leaderMarked:
			reasons = append(reasons, fmt.Sprintf("%s: no member marked leader (%d members)", name, len(status.Members)))
		}
	}

	return nil, nil, &NoLeaderError{LastErr: lastErr, Reasons: reasons}
}

// leaderOf matches the leader a status names to a node of the cluster: the
// member flagged as leader first, else the status' LeaderID.
func (tc *TestCluster) leaderOf(status *cluster.ClusterStatus) (*TestNode, quicbaas.Client, bool) {
	ids := make([]string, 0, len(status.Members)+1)
	for _, member := range status.Members {
		if member.IsLeader {
			ids = append(ids, member.ID)
		}
	}
	if status.LeaderID != "" {
		ids = append(ids, status.LeaderID)
	}

	for _, id := range ids {
		leaderID, err := strconv.ParseUint(id, 10, 64)
		if err != nil {
			continue
		}
		for j, n := range tc.Nodes {
			if n.ID == leaderID {
				tc.Nodes[j].IsLeader = true
				return tc.Nodes[j], tc.Clients[j], true
			}
		}
	}
	return nil, nil, false
}

// ClusterStatusRefusedError reports that a node refused the cluster status
// call as unauthenticated or forbidden.
type ClusterStatusRefusedError struct {
	NodeID   uint64
	Endpoint string
	Cause    error
}

func (e *ClusterStatusRefusedError) Error() string {
	return fmt.Sprintf("node %d (%s) refused the cluster status call: %v", e.NodeID, e.Endpoint, e.Cause)
}

func (e *ClusterStatusRefusedError) Unwrap() error { return e.Cause }

// NoLeaderError reports that no node's status named a leader of the cluster.
// LastErr is the last status error seen, nil if every node answered.
// Reasons records, for each node, why it did not name a leader.
type NoLeaderError struct {
	LastErr error
	Reasons []string
}

func (e *NoLeaderError) Error() string {
	msg := "no leader found in cluster: " + strings.Join(e.Reasons, "; ")
	if e.LastErr != nil {
		msg += fmt.Sprintf(" (last status error: %v)", e.LastErr)
	}
	return msg
}

func (e *NoLeaderError) Unwrap() error { return e.LastErr }

// connectToNode establishes a connection to a node using the SDK. The client
// carries no credential of its own: the caller passes quicbaas.WithAuthToken
// in opts, as Build does with the bearer it resolves.
func connectToNode(ctx context.Context, endpoint string, timeout time.Duration, retries int, retryBackoff time.Duration, opts ...quicbaas.Option) (quicbaas.Client, error) {
	var client quicbaas.Client
	var err error

	tlsCfg, err := IntegrationTLSConfig()
	if err != nil {
		return nil, err
	}

	clientOpts := append([]quicbaas.Option{
		quicbaas.WithTimeout(timeout),
		quicbaas.WithTLSConfig(tlsCfg),
	}, opts...)

	// Retry connection with exponential backoff
	backoff := retryBackoff
	for attempt := 0; attempt <= retries; attempt++ {
		client, err = quicbaas.NewClient(endpoint, clientOpts...)
		if err == nil {
			return client, nil
		}

		if attempt < retries {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			backoff *= 2
			if backoff > 5*time.Second {
				backoff = 5 * time.Second
			}
		}
	}

	return nil, fmt.Errorf("failed to connect after %d attempts: %w", retries+1, err)
}
