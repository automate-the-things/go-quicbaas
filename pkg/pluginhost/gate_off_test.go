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

//go:build !quicbaas_plugin_host

package pluginhost

import (
	"errors"
	"strings"
	"testing"
)

func TestRequire_WithoutTheTag(t *testing.T) {
	if Enabled {
		t.Fatal("Enabled is true in a build without the tag")
	}
	err := Require()
	if !errors.Is(err, ErrNotBuilt) {
		t.Fatalf("Require() = %v, want an error matching ErrNotBuilt", err)
	}
	if !strings.Contains(err.Error(), "-tags quicbaas_plugin_host") {
		t.Fatalf("error %q does not say how to build the plugin host in", err)
	}
}
