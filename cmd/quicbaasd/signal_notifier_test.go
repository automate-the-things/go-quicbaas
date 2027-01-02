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

package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestSignalNotifier_LinkedOnlyWithItsBuildTag proves the daemon links the
// Signal bridge when it is built with quicbaas_signal and not otherwise. The
// test itself runs in either build.
func TestSignalNotifier_LinkedOnlyWithItsBuildTag(t *testing.T) {
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	for _, tc := range []struct {
		name   string
		args   []string
		linked bool
	}{
		{"no tag", []string{"list", "-deps", "."}, false},
		{"quicbaas_signal", []string{"list", "-deps", "-tags", "quicbaas_signal", "."}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := exec.Command(goTool, tc.args...).CombinedOutput()
			if err != nil {
				t.Fatalf("go %s: %v\n%s", strings.Join(tc.args, " "), err, out)
			}
			deps := strings.Fields(string(out))
			for _, pkg := range []string{
				"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge",
				"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge/firstresponder",
			} {
				if got := slices.Contains(deps, pkg); got != tc.linked {
					t.Errorf("the daemon links %s = %v, want %v", pkg, got, tc.linked)
				}
			}
		})
	}
}
