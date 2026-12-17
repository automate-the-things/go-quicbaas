package server

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// portBook is a host port allocator for the launcher tests: a port is
// handed out once, a wanted port is refused while it is taken, and an
// unwanted request gets the next free one.
type portBook struct {
	used map[int]bool
	next int
}

func newPortBook() *portBook { return &portBook{used: map[int]bool{}, next: 41000} }

func (b *portBook) free(_ string, want int) (int, error) {
	if want > 0 {
		if b.used[want] {
			return 0, errors.New("port in use")
		}
		b.used[want] = true
		return want, nil
	}
	for b.used[b.next] {
		b.next++
	}
	b.used[b.next] = true
	return b.next, nil
}

func endpointTestService(tenant, slot string) *serviceplane.Service {
	svc := identityTestService(serviceplane.Manifest{Ports: []serviceplane.Port{{Name: "https", Port: 8443, Protocol: "tcp"}}})
	svc.Tenant, svc.Manifest.Tenant, svc.Slot = tenant, tenant, slot
	return svc
}

// hostPortOf returns the host port the launch published container port
// 8443 on, and checks the mapping is never port:port.
func hostPortOf(t *testing.T, fake *fakeServiceContainers) int {
	t.Helper()
	spec := fake.runs[len(fake.runs)-1]
	if len(spec.Ports) != 1 {
		t.Fatalf("published ports %v, want one", spec.Ports)
	}
	host, container, ok := strings.Cut(spec.Ports[0], ":")
	if !ok || container != "8443" {
		t.Fatalf("mapping %q, want <host>:8443", spec.Ports[0])
	}
	n, err := strconv.Atoi(host)
	if err != nil {
		t.Fatalf("mapping %q: %v", spec.Ports[0], err)
	}
	return n
}

func TestContainerLauncher_ServicePortsDifferPerSlotAndTenant(t *testing.T) {
	ctx := context.Background()
	fake := &fakeServiceContainers{}
	l := testLauncher(t, fake)
	l.freePort = newPortBook().free

	seen := map[int]string{}
	for _, c := range []struct{ tenant, slot string }{{"acme", "a"}, {"acme", "b"}, {"globex", "a"}} {
		svc := endpointTestService(c.tenant, c.slot)
		if err := l.Launch(ctx, svc); err != nil {
			t.Fatalf("Launch %s/%s: %v", c.tenant, c.slot, err)
		}
		port := hostPortOf(t, fake)
		if port == 8443 {
			t.Fatalf("%s/%s published port:port", c.tenant, c.slot)
		}
		if prior, ok := seen[port]; ok {
			t.Fatalf("%s/%s got host port %d, already given to %s", c.tenant, c.slot, port, prior)
		}
		seen[port] = c.tenant + "/" + c.slot
		if want := net.JoinHostPort(testServiceNode, strconv.Itoa(port)); svc.Endpoint != want {
			t.Fatalf("%s/%s endpoint %q, want %q", c.tenant, c.slot, svc.Endpoint, want)
		}
	}
}

func TestContainerLauncher_EndpointKeptAcrossRelaunchWhenFree(t *testing.T) {
	ctx := context.Background()
	fake := &fakeServiceContainers{}
	book := newPortBook()
	l := testLauncher(t, fake)
	l.freePort = book.free

	svc := endpointTestService("acme", "a")
	if err := l.Launch(ctx, svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	first := svc.Endpoint
	port := hostPortOf(t, fake)

	// The host port is released when the instance stops; a relaunch asks
	// for it again and keeps the endpoint the name is registered at.
	delete(book.used, port)
	if err := l.Launch(ctx, svc); err != nil {
		t.Fatalf("relaunch: %v", err)
	}
	if svc.Endpoint != first {
		t.Fatalf("relaunch endpoint %q, want the kept %q", svc.Endpoint, first)
	}

	// A taken port is not shared: the relaunch moves to a port of its own.
	if err := l.Launch(ctx, svc); err != nil {
		t.Fatalf("relaunch on a taken port: %v", err)
	}
	if svc.Endpoint == first {
		t.Fatalf("relaunch kept %q while the port was taken", first)
	}

	// An endpoint on another node is never taken as a port hint.
	other := endpointTestService("acme", "b")
	other.Endpoint = net.JoinHostPort("elsewhere.example", "41999")
	if err := l.Launch(ctx, other); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if got := hostPortOf(t, fake); got == 41999 {
		t.Fatalf("took the port hint of another node's endpoint")
	}
}
