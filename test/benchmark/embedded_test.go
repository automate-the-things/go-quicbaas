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

package benchmark

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

const (
	// benchEntityType is the entity type of every key the benchmarks write.
	benchEntityType = "bench"

	// benchTrustDomain is the trust domain of the benchmark server: the first
	// boot refuses to run without one.
	benchTrustDomain = "quicbaas.example.test"

	// populateBatchSize is the number of keys one batch of populate writes.
	populateBatchSize = 100

	embeddedReadyTimeout    = 30 * time.Second
	embeddedShutdownTimeout = 30 * time.Second
)

// embeddedServer is a QuicBaaS server in the test process, called through the
// embedded transport of the Go SDK.
type embeddedServer struct {
	client quicbaas.Client
}

// startEmbeddedServer starts a single-node server on tb.TempDir and returns
// once it accepts a write. The client and the server stop in tb.Cleanup.
func startEmbeddedServer(tb testing.TB) *embeddedServer {
	tb.Helper()

	dir := tb.TempDir()
	cfg := config.EmbeddedConfig()
	cfg.IAM.SPIFFETrustDomain = benchTrustDomain
	cfg.Storage.DataDir = filepath.Join(dir, "data")
	cfg.Storage.WALDir = filepath.Join(dir, "wal")
	cfg.Raft.NodeID = 1
	cfg.Logging.Level = "error"
	cfg.Server.Embedded = true

	srv, err := server.NewServer(cfg)
	require.NoError(tb, err, "create the embedded server")
	require.NoError(tb, srv.Start(), "start the embedded server")
	tb.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), embeddedShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			tb.Errorf("stop the embedded server: %v", err)
		}
	})

	client, err := quicbaas.NewClient("embedded://local", quicbaas.WithEmbedded(srv.Service()))
	require.NoError(tb, err, "create the embedded client")
	tb.Cleanup(func() {
		if err := client.Close(); err != nil {
			tb.Errorf("close the embedded client: %v", err)
		}
	})

	s := &embeddedServer{client: client}
	require.Eventually(tb, func() bool {
		return s.put(context.Background(), 0, []byte("ready")) == nil
	}, embeddedReadyTimeout, 50*time.Millisecond, "the embedded server accepts no write")
	return s
}

// put stores data under the key id.
func (s *embeddedServer) put(ctx context.Context, id uint64, data []byte) error {
	_, err := s.client.KV().Put(ctx, &service.PutRequest{EntityType: benchEntityType, ID: id, Data: data})
	return err
}

// get reads the key id from the store. A missing key is an error.
func (s *embeddedServer) get(ctx context.Context, id uint64) ([]byte, error) {
	resp, err := s.client.KV().Get(ctx, &service.GetRequest{
		EntityType: benchEntityType, ID: id, Consistency: service.ConsistencyLevelLinearizable,
	})
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// delete removes the key id.
func (s *embeddedServer) delete(ctx context.Context, id uint64) error {
	_, err := s.client.KV().Delete(ctx, &service.DeleteRequest{EntityType: benchEntityType, ID: id})
	return err
}

// putBatch stores data under count keys that start at first, in one call.
func (s *embeddedServer) putBatch(ctx context.Context, first uint64, count int, data []byte) error {
	reqs := make([]*service.PutRequest, count)
	for i := range reqs {
		reqs[i] = &service.PutRequest{EntityType: benchEntityType, ID: first + uint64(i), Data: data}
	}
	_, err := s.client.Batch().Put(ctx, reqs)
	return err
}

// populate stores data under the keys 0 to count-1. It is set-up: call it
// before the timer starts.
func (s *embeddedServer) populate(tb testing.TB, count int, data []byte) {
	tb.Helper()
	for first := 0; first < count; first += populateBatchSize {
		size := min(populateBatchSize, count-first)
		require.NoError(tb, s.putBatch(context.Background(), uint64(first), size, data), "store the keys from %d", first)
	}
}

// TestEmbeddedServerServesKeyValueCalls: each call of the helper reaches the
// server, so what one call writes the next one reads.
func TestEmbeddedServerServesKeyValueCalls(t *testing.T) {
	s := startEmbeddedServer(t)
	ctx := context.Background()

	require.NoError(t, s.put(ctx, 1, []byte("first")))
	got, err := s.get(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, []byte("first"), got)

	require.NoError(t, s.put(ctx, 1, []byte("second")))
	got, err = s.get(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, []byte("second"), got, "an update is read back")

	require.NoError(t, s.delete(ctx, 1))
	_, err = s.get(ctx, 1)
	require.Error(t, err, "a deleted key is an error")

	const count = populateBatchSize + 1
	s.populate(t, count, []byte("batch"))
	for _, id := range []uint64{0, populateBatchSize - 1, count - 1} {
		got, err = s.get(ctx, id)
		require.NoError(t, err, "key %d", id)
		require.Equal(t, []byte("batch"), got, "key %d", id)
	}
	_, err = s.get(ctx, count)
	require.Error(t, err, "populate stores no key after the last one")
}
