//go:build kubernetes

package kubernetes

import "testing"

func TestRequire_WithTagAllowsComponent(t *testing.T) {
	if !Enabled {
		t.Fatal("Enabled is false in a build with the kubernetes tag")
	}
	if err := Require(ComponentCRI); err != nil {
		t.Fatalf("Require(ComponentCRI) = %v in a build with the kubernetes tag", err)
	}
}
