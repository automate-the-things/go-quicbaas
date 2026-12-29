// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package orchestration

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// measuringStub is a runtime that resolves a launch's references itself.
type measuringStub struct{ container.ContainerRuntime }

func (measuringStub) ResolvesConfigAfterMeasure() bool { return true }

// A runtime that wraps a measuring one resolves references; one that wraps
// a plain runtime does not.
func TestResolvesConfig_FollowsWrappers(t *testing.T) {
	measuring, plain := measuringStub{}, struct{ container.ContainerRuntime }{}
	for name, tc := range map[string]struct {
		rt   container.ContainerRuntime
		want bool
	}{
		"measuring":         {measuring, true},
		"wrapped measuring": {&VolumeRuntime{ContainerRuntime: measuring}, true},
		"plain":             {plain, false},
		"wrapped plain":     {&VolumeRuntime{ContainerRuntime: plain}, false},
	} {
		if got := container.ResolvesConfig(tc.rt); got != tc.want {
			t.Fatalf("%s: ResolvesConfig = %v, want %v", name, got, tc.want)
		}
	}
}
