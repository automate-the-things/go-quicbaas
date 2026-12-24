//go:build quicbaas_plugin_host

package pluginhost

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost/internal/host"
)

func TestOpen_EnabledRunsInItsPlace(t *testing.T) {
	for _, place := range []Place{Member, Node} {
		h, err := Open(Config{Enabled: true}, place)
		if err != nil {
			t.Fatalf("Open(enabled, %s): %v", place, err)
		}
		if !h.On() {
			t.Fatalf("Open(enabled, %s) returned a host that is off", place)
		}
		running, ok := h.running.(*host.Host)
		if !ok || running.Place() != string(place) {
			t.Errorf("Open(enabled, %s) runs %#v, want the host in that place", place, h.running)
		}
		for range 2 {
			if err := h.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		}
	}
}
