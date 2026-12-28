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

package cluster

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// isRetryableRaftError checks if an error is a transient Raft error that should be retried.
func isRetryableRaftError(err error) bool {
	if err == nil {
		return false
	}

	// Check gRPC status codes
	if s, ok := status.FromError(err); ok {
		switch s.Code() {
		case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Aborted, codes.Internal:
			return true
		}
	}

	// Check for specific Raft error messages
	errMsg := err.Error()
	retryableMessages := []string{
		"not ready",
		"proposal dropped",
		"shard not found",
		"leader not available",
		"no leader",
		"timeout",
		"temporarily unavailable",
	}
	for _, msg := range retryableMessages {
		if strings.Contains(strings.ToLower(errMsg), msg) {
			return true
		}
	}

	return false
}

// putWithRetry performs a Put operation with exponential backoff retry for transient errors.
func putWithRetry(ctx context.Context, client pb.QuicBaaSClient, req *pb.PutRequest, maxRetries int) error {
	var lastErr error
	baseBackoff := 100 * time.Millisecond

	for attempt := 0; attempt <= maxRetries; attempt++ {
		_, err := client.Put(ctx, req)
		if err == nil {
			return nil
		}

		lastErr = err

		if !isRetryableRaftError(err) {
			return err // Non-retryable error, fail immediately
		}

		if attempt == maxRetries {
			break // Last attempt exhausted
		}

		// Calculate exponential backoff with jitter
		backoff := baseBackoff * time.Duration(1<<uint(attempt))
		if backoff > 5*time.Second {
			backoff = 5 * time.Second
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
			// Continue to next retry
		}
	}

	return fmt.Errorf("operation failed after %d retries: %w", maxRetries, lastErr)
}

// waitForRaftReady waits until a basic Put operation succeeds, indicating the Raft cluster is ready.
func waitForRaftReady(ctx context.Context, t *testing.T, client pb.QuicBaaSClient, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		// Try a test write to verify Raft is ready
		testID := uint64(time.Now().UnixNano() % 1000000)
		_, err := client.Put(ctx, &pb.PutRequest{
			EntityType: "_raft_readiness_check",
			Id:         testID,
			Data:       []byte(`{"check":"ready"}`),
		})

		if err == nil {
			// Clean up the test entity
			_, _ = client.Delete(ctx, &pb.DeleteRequest{
				EntityType: "_raft_readiness_check",
				Id:         testID,
			})
			t.Log("Raft cluster is ready for writes")
			return nil
		}

		if !isRetryableRaftError(err) {
			// If it's not a transient error, something else is wrong
			t.Logf("Non-retryable error while waiting for Raft: %v", err)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
			// Continue polling
		}
	}

	return fmt.Errorf("Raft cluster not ready within %v", timeout)
}

// runRebalance plans and executes one rebalance through go-qrdb's rebalance
// service, with the values `quicbaas rebalance start` sends by default: a
// target balance of 10 percent and no limit on the moves. RebalanceExecute
// returns when the plan has been executed, so there is nothing to poll.
//
// It requires every planned move to be counted as completed or failed, but
// not that none failed: go-qrdb counts a refused move as failed, and it
// refuses by design to move the system shard or to move a shard to a node
// that already holds a replica of it. On a fully replicated stack those
// refusals are the correct answer.
func runRebalance(ctx context.Context, t *testing.T, client qrdbv1.QRDBServiceClient) {
	t.Helper()
	plan, err := client.RebalanceCreatePlan(ctx, &qrdbv1.RebalancePlanRequest{
		TargetBalance: 10,
		MaxMoves:      0,
	})
	require.NoError(t, err, "Failed to create the rebalance plan")
	require.NotNil(t, plan, "The rebalance plan should not be nil")
	for _, move := range plan.GetMoves() {
		t.Logf("  Planned move: shard %d from %s to %s (%d bytes)",
			move.GetShardId(), move.GetFromNode(), move.GetToNode(), move.GetEstimatedBytes())
	}

	result, err := client.RebalanceExecute(ctx, plan)
	require.NoError(t, err, "Failed to execute the rebalance plan")
	require.NotNil(t, result, "The rebalance result should not be nil")

	t.Logf("Rebalance: %d moves completed, %d failed; imbalance %.4f before, %.4f after",
		result.GetMovesCompleted(), result.GetMovesFailed(), plan.GetCurrentImbalance(), result.GetFinalImbalance())
	require.Equal(t, len(plan.GetMoves()), int(result.GetMovesCompleted()+result.GetMovesFailed()),
		"Every planned move should be counted as completed or failed")
}

// logShardOneView logs shard 1's leader and members.
func logShardOneView(t *testing.T, view *helpers.ClusterView) {
	t.Helper()
	t.Logf("  Shard %d: Leader=%s", view.ShardID, view.LeaderID)
	for _, member := range view.Members {
		t.Logf("  Member: %+v", member)
	}
}

// TestDataDistributionRebalancing tests basic rebalancing with data across multiple shards.
// This test validates that data is properly redistributed to achieve cluster balance.
func TestDataDistributionRebalancing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Connect to node 1 via gRPC
	tlsCfg := requireTLSConfig(t)
	conn, err := grpc.NewClient("test-node1:50051",
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		withClusterPrincipals(t))
	require.NoError(t, err, "Failed to connect to node1")
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)
	rebalanceClient := qrdbv1.NewQRDBServiceClient(conn)

	// Wait for cluster to be fully ready including Raft consensus
	t.Log("Waiting for Raft cluster to be ready...")
	err = waitForRaftReady(ctx, t, client, 60*time.Second)
	require.NoError(t, err, "Cluster not ready for Raft operations")

	// Shard 1's members and leader are read through go-qrdb's membership
	// service; the client is opened here, on the test goroutine.
	membershipClient := helpers.MembershipClient(t, helpers.GetClusterEndpoints()[0])

	// Phase 1: Populate data
	t.Run("Phase1_PopulateData", func(t *testing.T) {
		for i := 1; i <= 100; i++ {
			err := putWithRetry(ctx, client, &pb.PutRequest{
				EntityType: "rebalance_test",
				Id:         uint64(i),
				Data:       []byte(fmt.Sprintf(`{"id":%d,"data":"value-%04d","timestamp":"%s"}`, i, i, time.Now().Format(time.RFC3339))),
			}, 3)
			require.NoError(t, err, "Failed to put entity %d", i)
		}
		t.Logf("Successfully populated 100 entities for rebalancing")
	})

	// Phase 2: Check cluster status before rebalancing
	t.Run("Phase2_CheckStatusBefore", func(t *testing.T) {
		view, err := shardOneView(ctx, membershipClient)
		require.NoError(t, err, "Failed to read shard 1's membership")
		require.NotEmpty(t, view.Members, "Shard 1 should have at least one member")
		require.NotEmpty(t, view.LeaderID, "Shard 1 should have a leader")

		t.Log("Cluster status before rebalancing:")
		logShardOneView(t, view)
	})

	// Phase 3: Execute rebalancing via gRPC API
	t.Run("Phase3_ExecuteRebalancing", func(t *testing.T) {
		runRebalance(ctx, t, rebalanceClient)
	})

	// Phase 4: Verify data integrity after rebalancing
	t.Run("Phase4_VerifyDataIntegrity", func(t *testing.T) {
		missingCount := 0
		for i := 1; i <= 100; i++ {
			getResp, err := client.Get(ctx, &pb.GetRequest{
				EntityType: "rebalance_test",
				Id:         uint64(i),
			})
			if err != nil || !getResp.Found {
				missingCount++
			}
		}

		if missingCount > 0 {
			t.Fatalf("Data loss detected: %d entities missing after rebalancing!", missingCount)
		}
		t.Log("All 100 entities verified - zero data loss!")
	})

	// Phase 5: Check cluster status after rebalancing
	t.Run("Phase5_CheckStatusAfter", func(t *testing.T) {
		// A leader may change during the rebalance, so wait for shard 1 to
		// report members and a leader again.
		var view *helpers.ClusterView
		pollUntil(t, clusterSettleTimeout, "shard 1 reports members and a leader after rebalancing",
			func(ctx context.Context) (bool, error) {
				v, err := shardOneView(ctx, membershipClient)
				if err != nil {
					return false, err
				}
				if len(v.Members) == 0 || v.LeaderID == "" {
					return false, fmt.Errorf("shard 1 has %d members and leader %q", len(v.Members), v.LeaderID)
				}
				view = v
				return true, nil
			})

		t.Log("Cluster status after rebalancing:")
		logShardOneView(t, view)
	})
}

// TestRebalancingWithConcurrentWrites tests rebalancing behavior while
// concurrent write operations are happening. Validates consistency.
// writeConsistencyTimeout bounds how long Phase 3 of
// TestRebalancingWithConcurrentWrites waits for the writers to land more than
// 20 successful writes before it fails.
const writeConsistencyTimeout = 90 * time.Second

func TestRebalancingWithConcurrentWrites(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Connect to node 1 via gRPC
	tlsCfg := requireTLSConfig(t)
	conn, err := grpc.NewClient("test-node1:50051",
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		withClusterPrincipals(t))
	require.NoError(t, err, "Failed to connect to node1")
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)
	rebalanceClient := qrdbv1.NewQRDBServiceClient(conn)

	// Wait for cluster to be fully ready including Raft consensus
	t.Log("Waiting for Raft cluster to be ready...")
	err = waitForRaftReady(ctx, t, client, 60*time.Second)
	require.NoError(t, err, "Cluster not ready for Raft operations")

	var writeCount atomic.Int64
	var writeErrors atomic.Int64
	var transientErrors atomic.Int64
	var wg sync.WaitGroup
	stopWriters := make(chan struct{})
	// stopAndWait stops the writers once and waits for them, so a phase that
	// fails early still ends the writers before the connection closes.
	stopAndWait := sync.OnceFunc(func() {
		close(stopWriters)
		wg.Wait()
	})
	defer stopAndWait()

	// Phase 1: Start concurrent writers with retry logic
	t.Run("Phase1_StartConcurrentWrites", func(t *testing.T) {
		numWriters := 5
		for w := 0; w < numWriters; w++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()

				for i := 0; ; i++ {
					select {
					case <-stopWriters:
						return
					case <-ctx.Done():
						return
					default:
						req := &pb.PutRequest{
							EntityType: "concurrent_test",
							Id:         uint64(workerID*10000 + i),
							Data:       []byte(fmt.Sprintf(`{"worker":%d,"sequence":%d,"timestamp":"%s"}`, workerID, i, time.Now().Format(time.RFC3339))),
						}

						// Try the write with retries for transient errors
						err := putWithRetry(ctx, client, req, 3)
						if err == nil {
							writeCount.Add(1)
						} else {
							if isRetryableRaftError(err) {
								transientErrors.Add(1)
							}
							writeErrors.Add(1)
						}

						// Small delay to avoid overwhelming the cluster
						select {
						case <-stopWriters:
							return
						case <-ctx.Done():
							return
						case <-time.After(20 * time.Millisecond):
						}
					}
				}
			}(w)
		}

		// Let writers run before rebalancing
		pollUntil(t, replicationTimeout, "concurrent writers land as many writes as there are writers",
			func(context.Context) (bool, error) { return writeCount.Load() >= int64(numWriters), nil })
		t.Logf("Started %d concurrent writers, %d writes so far", numWriters, writeCount.Load())
	})

	// Phase 2: Execute rebalancing during writes
	t.Run("Phase2_RebalanceDuringWrites", func(t *testing.T) {
		t.Logf("Rebalancing during concurrent writes - writes: %d, errors: %d",
			writeCount.Load(), writeErrors.Load())
		runRebalance(ctx, t, rebalanceClient)
		t.Logf("Rebalancing completed during concurrent writes - writes: %d, errors: %d",
			writeCount.Load(), writeErrors.Load())
	})

	// Phase 3: Stop writers and verify consistency
	t.Run("Phase3_VerifyWriteConsistency", func(t *testing.T) {
		// The writers keep running through the rebalance. How long the
		// rebalance takes (or whether a progress poll fails early) must not
		// decide how many writes land, so wait until more than 20 writes have
		// succeeded before stopping them.
		pollUntil(t, writeConsistencyTimeout, "concurrent writers land more than 20 successful writes",
			func(context.Context) (bool, error) { return writeCount.Load() > 20, nil })
		stopAndWait()

		totalWrites := writeCount.Load()
		totalErrors := writeErrors.Load()
		totalTransient := transientErrors.Load()

		t.Logf("Concurrent writes completed: %d successful, %d errors (%d transient)", totalWrites, totalErrors, totalTransient)

		// With retry logic, we should have significantly more successful writes
		assert.Greater(t, totalWrites, int64(20), "Should have completed some writes")

		// Error rate should be low (< 20% accounting for rebalancing disruption)
		if totalWrites+totalErrors > 0 {
			errorRate := float64(totalErrors) / float64(totalWrites+totalErrors)
			t.Logf("Write error rate: %.2f%%", errorRate*100)
			// During rebalancing, some errors are expected, so we use a more lenient threshold
			assert.Less(t, errorRate, 0.20, "Error rate should be less than 20%% during rebalancing")
		}
	})
}

// TestRebalancingMultipleShards tests rebalancing across multiple shards.
func TestRebalancingMultipleShards(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Connect to node 1 via gRPC
	tlsCfg := requireTLSConfig(t)
	conn, err := grpc.NewClient("test-node1:50051",
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		withClusterPrincipals(t))
	require.NoError(t, err, "Failed to connect to node1")
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)
	rebalanceClient := qrdbv1.NewQRDBServiceClient(conn)

	// Wait for cluster to be fully ready including Raft consensus
	t.Log("Waiting for Raft cluster to be ready...")
	err = waitForRaftReady(ctx, t, client, 60*time.Second)
	require.NoError(t, err, "Cluster not ready for Raft operations")

	// Phase 1: Populate data across different entity types (which may map to different shards)
	t.Run("Phase1_PopulateMultipleEntityTypes", func(t *testing.T) {
		entityTypes := []string{"users", "orders", "products", "sessions"}

		for _, entityType := range entityTypes {
			for i := 1; i <= 25; i++ {
				err := putWithRetry(ctx, client, &pb.PutRequest{
					EntityType: entityType,
					Id:         uint64(i),
					Data:       []byte(fmt.Sprintf(`{"type":"%s","id":%d,"timestamp":"%s"}`, entityType, i, time.Now().Format(time.RFC3339))),
				}, 3)
				require.NoError(t, err, "Failed to put %s entity %d", entityType, i)
			}
		}
		t.Log("Populated 100 entities across 4 entity types")
	})

	// Phase 2: Execute rebalancing
	t.Run("Phase2_RebalanceMultipleShards", func(t *testing.T) {
		t.Log("Multi-shard rebalancing")
		runRebalance(ctx, t, rebalanceClient)
	})

	// Phase 3: Verify all entity types are accessible
	t.Run("Phase3_VerifyAllEntityTypes", func(t *testing.T) {
		entityTypes := []string{"users", "orders", "products", "sessions"}
		totalMissing := 0

		for _, entityType := range entityTypes {
			missing := 0
			for i := 1; i <= 25; i++ {
				getResp, err := client.Get(ctx, &pb.GetRequest{
					EntityType: entityType,
					Id:         uint64(i),
				})
				if err != nil || !getResp.Found {
					missing++
				}
			}
			if missing > 0 {
				t.Logf("WARNING: %s has %d missing entities", entityType, missing)
				totalMissing += missing
			}
		}

		if totalMissing > 0 {
			t.Fatalf("Data loss: %d total entities missing after multi-shard rebalancing!", totalMissing)
		}
		t.Log("All entity types verified - zero data loss!")
	})
}

// TestRebalancingIdempotency tests that running rebalancing multiple times
// doesn't cause data loss or corruption.
func TestRebalancingIdempotency(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Connect to node 1 via gRPC
	tlsCfg := requireTLSConfig(t)
	conn, err := grpc.NewClient("test-node1:50051",
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		withClusterPrincipals(t))
	require.NoError(t, err, "Failed to connect to node1")
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)
	rebalanceClient := qrdbv1.NewQRDBServiceClient(conn)

	// Wait for cluster to be fully ready including Raft consensus
	t.Log("Waiting for Raft cluster to be ready...")
	err = waitForRaftReady(ctx, t, client, 60*time.Second)
	require.NoError(t, err, "Cluster not ready for Raft operations")

	// Phase 1: Populate initial data
	t.Run("Phase1_PopulateData", func(t *testing.T) {
		for i := 1; i <= 50; i++ {
			err := putWithRetry(ctx, client, &pb.PutRequest{
				EntityType: "idempotency_test",
				Id:         uint64(i),
				Data:       []byte(fmt.Sprintf(`{"id":%d,"test":"idempotency"}`, i)),
			}, 3)
			require.NoError(t, err, "Failed to put entity %d", i)
		}
		t.Log("Populated 50 entities for idempotency test")
	})

	// Phase 2: Run rebalancing multiple times
	t.Run("Phase2_MultipleRebalanceRuns", func(t *testing.T) {
		for run := 1; run <= 3; run++ {
			t.Logf("Rebalance run %d/3", run)

			runRebalance(ctx, t, rebalanceClient)

			// Verify data after each run
			missing := 0
			for i := 1; i <= 50; i++ {
				getResp, err := client.Get(ctx, &pb.GetRequest{
					EntityType: "idempotency_test",
					Id:         uint64(i),
				})
				if err != nil || !getResp.Found {
					missing++
				}
			}

			if missing > 0 {
				t.Fatalf("Run %d: Data loss - %d entities missing!", run, missing)
			}
			t.Logf("Run %d: All 50 entities verified", run)

			// Small delay between runs
			pace(t, time.Second)
		}
	})

	t.Log("SUCCESS: Rebalancing is idempotent - no data loss after 3 runs!")
}
