package kubernetes

import (
	"errors"
	"strings"
	"testing"
)

func TestRequire_RefusesEmptyComponent(t *testing.T) {
	err := Require("")
	if !errors.Is(err, ErrNoComponent) {
		t.Fatalf("Require(\"\") = %v, want ErrNoComponent", err)
	}
	if errors.Is(err, ErrNotBuilt) {
		t.Fatalf("Require(\"\") = %v, must not read as a missing build", err)
	}
}

func TestNotBuiltError_NamesComponentAndTag(t *testing.T) {
	err := error(&NotBuiltError{Component: ComponentCRI})
	msg := err.Error()
	for _, want := range []string{ComponentCRI, "-tags " + BuildTag, "off by default"} {
		if !strings.Contains(msg, want) {
			t.Errorf("NotBuiltError message %q lacks %q", msg, want)
		}
	}
	if !errors.Is(err, ErrNotBuilt) {
		t.Errorf("errors.Is(NotBuiltError, ErrNotBuilt) = false")
	}
	if errors.Is(err, ErrNoComponent) {
		t.Errorf("NotBuiltError matches ErrNoComponent")
	}
}

func TestBuildTagIsKubernetes(t *testing.T) {
	if BuildTag != "kubernetes" {
		t.Fatalf("BuildTag = %q, the SPEC row names the shared tag kubernetes", BuildTag)
	}
}
