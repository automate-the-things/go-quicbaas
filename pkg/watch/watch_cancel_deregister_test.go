package watch

import (
	"context"
	"testing"
	"time"
)

// TestWatch_CancelDeregisters checks that cancelling a Watch's context drops
// its registration: a closed watcher leaves no watch behind in the shards.
func TestWatch_CancelDeregisters(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []WatchOption
	}{
		{name: "exact"},
		{name: "prefix", opts: []WatchOption{WithPrefix()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewManager()
			ctx, cancel := context.WithCancel(context.Background())
			events, err := m.Watch(ctx, "config/db", tc.opts...)
			if err != nil {
				t.Fatalf("Watch: %v", err)
			}
			if got := m.GetStats().TotalWatches; got != 1 {
				t.Fatalf("TotalWatches after Watch = %d, want 1", got)
			}

			cancel()
			select {
			case _, ok := <-events:
				if ok {
					t.Fatal("event delivered after cancel")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("event channel stayed open after cancel")
			}
			if got := m.GetStats().TotalWatches; got != 0 {
				t.Fatalf("TotalWatches after cancel = %d, want 0", got)
			}
			// A write after the cancel finds no watch to deliver to.
			m.NotifyPut([]byte("config/db"), nil, []byte("v"), 1, 1)
		})
	}
}
