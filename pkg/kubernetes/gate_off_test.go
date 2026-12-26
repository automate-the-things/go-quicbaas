//go:build !kubernetes

package kubernetes

import (
	"errors"
	"strings"
	"testing"
)

func TestRequire_WithoutTagReturnsDescriptiveError(t *testing.T) {
	if Enabled {
		t.Fatal("Enabled is true in a build without the kubernetes tag")
	}
	err := Require(ComponentCRI)
	if err == nil {
		t.Fatal("Require(ComponentCRI) = nil in a build without the kubernetes tag")
	}
	if !errors.Is(err, ErrNotBuilt) {
		t.Fatalf("Require(ComponentCRI) = %v, want an error matching ErrNotBuilt", err)
	}
	var nb *NotBuiltError
	if !errors.As(err, &nb) || nb.Component != ComponentCRI {
		t.Fatalf("Require(ComponentCRI) = %#v, want *NotBuiltError{Component: %q}", err, ComponentCRI)
	}
	if !strings.Contains(err.Error(), "-tags kubernetes") {
		t.Fatalf("error %q does not say how to build the component in", err)
	}
}
