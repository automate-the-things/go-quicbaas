package serviceplane

import (
	"context"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// owningLauncher places a new service on its node, as the node's launcher
// does, and records the owner every later launch and halt was sent with.
type owningLauncher struct {
	*launcher
	node string
	mu   sync.Mutex
	sent []string
}

func (o *owningLauncher) Launch(ctx context.Context, svc *Service) error {
	if svc.Node == "" {
		svc.Node = o.node
	}
	o.mu.Lock()
	o.sent = append(o.sent, "launch@"+svc.Node)
	o.mu.Unlock()
	return o.launcher.Launch(ctx, svc)
}

func (o *owningLauncher) Halt(ctx context.Context, svc *Service) error {
	o.mu.Lock()
	o.sent = append(o.sent, "halt@"+svc.Node)
	o.mu.Unlock()
	return o.launcher.Halt(ctx, svc)
}

// The owning agent the launcher chose at deploy is stored with the record
// and every later verb is sent to it, on whichever node serves the verb.
func TestServiceLauncher_OwningAgentPersists(t *testing.T) {
	ol := &owningLauncher{launcher: &launcher{}, node: "node-a"}
	f := newFixture(t, func(c *Config) { c.Launcher = ol })
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	got, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || got.Node != "node-a" {
		t.Fatalf("stored owner = %v, %v; want node-a", got, err)
	}
	// A second node's launcher would place elsewhere: the stored owner wins.
	ol.node = "node-b"
	if _, err := f.plane.Restart(ctx, "acme", "web"); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if _, err := f.plane.Stop(ctx, "acme", "web"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	want := []string{"launch@node-a", "halt@node-a", "launch@node-a", "halt@node-a"}
	ol.mu.Lock()
	defer ol.mu.Unlock()
	if len(ol.sent) != len(want) {
		t.Fatalf("sent %v, want %v", ol.sent, want)
	}
	for i := range want {
		if ol.sent[i] != want[i] {
			t.Fatalf("sent %v, want %v", ol.sent, want)
		}
	}
}
