//go:build !quicbaas_plugin_host

package pluginhost

import (
	"errors"
	"testing"
)

func TestOpen_EnabledIsRefusedWithoutTheTag(t *testing.T) {
	cfg := Config{Enabled: true}
	if err := cfg.Validate(); !errors.Is(err, ErrNotBuilt) {
		t.Errorf("Validate = %v, want ErrNotBuilt", err)
	}
	for _, place := range []Place{Member, Node} {
		h, err := Open(cfg, place)
		if !errors.Is(err, ErrNotBuilt) || h != nil {
			t.Errorf("Open(enabled, %s) = %v, %v, want no host and ErrNotBuilt", place, h, err)
		}
	}
	if running, err := open(Member); !errors.Is(err, ErrNotBuilt) || running != nil {
		t.Errorf("open = %v, %v, want nothing and ErrNotBuilt", running, err)
	}
}
