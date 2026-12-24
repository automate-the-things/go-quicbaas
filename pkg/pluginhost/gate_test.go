package pluginhost

import (
	"errors"
	"strings"
	"testing"
)

func TestOpen_OffByDefault(t *testing.T) {
	for _, place := range []Place{Member, Node} {
		h, err := Open(Config{}, place)
		if err != nil {
			t.Fatalf("Open(zero config, %s): %v", place, err)
		}
		if h.On() {
			t.Errorf("Open(zero config, %s) runs a host; the default must be off", place)
		}
		if err := h.Close(); err != nil {
			t.Errorf("Close of a host that is off: %v", err)
		}
	}
}

func TestOpen_RefusesUnknownPlace(t *testing.T) {
	for _, place := range []Place{"", "client"} {
		for _, enabled := range []bool{false, true} {
			h, err := Open(Config{Enabled: enabled}, place)
			var unknown *UnknownPlaceError
			if !errors.As(err, &unknown) || unknown.Place != place {
				t.Errorf("Open(enabled=%t, %q) = %v, want *UnknownPlaceError naming it", enabled, place, err)
			}
			if h != nil {
				t.Errorf("Open(enabled=%t, %q) returned a host with its refusal", enabled, place)
			}
		}
	}
}

func TestNotBuiltError_NamesTheTag(t *testing.T) {
	err := error(&NotBuiltError{})
	if !errors.Is(err, ErrNotBuilt) {
		t.Error("NotBuiltError does not match ErrNotBuilt")
	}
	if !strings.Contains(err.Error(), "-tags "+BuildTag) {
		t.Errorf("error %q does not say how to build the host in", err)
	}
}
