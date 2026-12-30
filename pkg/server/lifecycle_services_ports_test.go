package server

import (
	"net"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestLifecycleServicesFreeHostPort: a free TCP or UDP port is answered, and
// a port another listener holds is refused.
func TestLifecycleServicesFreeHostPort(t *testing.T) {
	for _, proto := range []string{"tcp", "udp"} {
		port, err := freeHostPort(proto, 0)
		if err != nil || port <= 0 {
			t.Fatalf("%s: freeHostPort(0) = %d, %v", proto, port, err)
		}
	}
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := freeHostPort("tcp", ln.Addr().(*net.TCPAddr).Port); err == nil {
		t.Fatal("a held TCP port is answered as free")
	}
	pc, err := net.ListenPacket("udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if _, err := freeHostPort("udp", pc.LocalAddr().(*net.UDPAddr).Port); err == nil {
		t.Fatal("a held UDP port is answered as free")
	}
}

// TestLifecycleServicesRollerAndLeader: the roller ID names the Raft node, or
// "node" without one; without a platform shard there is no leader check.
func TestLifecycleServicesRollerAndLeader(t *testing.T) {
	if got := (&Server{}).servicePlaneRollerID(); got != "node" {
		t.Errorf("roller ID without config = %q", got)
	}
	cfg := &config.Config{}
	cfg.Raft.NodeID = 7
	s := &Server{config: cfg}
	if got := s.servicePlaneRollerID(); got != "7" {
		t.Errorf("roller ID = %q, want 7", got)
	}
	if s.servicePlaneLeader(nil) != nil {
		t.Error("a leader check without a platform shard")
	}
}
