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

package embedded

import (
	"context"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/kmstenant"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/kv"
)

// TestKVClient_WatchClose_ReleasesServiceWatch opens a watch over the
// embedded transport on the real service with a parent context that is never
// cancelled, closes the watcher, and checks the service's watch manager drops
// the registration: closing the watcher alone ends the service watch.
func TestKVClient_WatchClose_ReleasesServiceWatch(t *testing.T) {
	store := qrdbsdk.NewMemoryKVStore()
	svc, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&unusedRaftNode{}).
		WithKMSManager(kmstenant.NewManager()).
		WithKVStoreProvider(func(uint64) interface{} { return store }).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })
	tr, err := New(svc)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	mgr := svc.WatchManager()
	require.NotNil(t, mgr)
	client := kv.NewClient(tr)

	for _, open := range []struct {
		name  string
		watch func() (kv.Watcher, error)
	}{
		{"exact", func() (kv.Watcher, error) { return client.Watch(context.Background(), "config/db") }},
		{"prefix", func() (kv.Watcher, error) { return client.WatchPrefix(context.Background(), "config/") }},
	} {
		t.Run(open.name, func(t *testing.T) {
			w, err := open.watch()
			require.NoError(t, err)
			require.Eventually(t, func() bool { return mgr.GetStats().TotalWatches == 1 },
				kvWatchTestTimeout, 10*time.Millisecond, "the watch never reached the service")

			require.NoError(t, w.Close())
			require.Eventually(t, func() bool { return mgr.GetStats().TotalWatches == 0 },
				kvWatchTestTimeout, 10*time.Millisecond,
				"closing the watcher left the service watch registered")
		})
	}
}
