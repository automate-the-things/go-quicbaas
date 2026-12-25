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

//go:build quicbaas_plugin_host

package pluginhost

import "testing"

func TestRequire_WithTheTag(t *testing.T) {
	if !Enabled {
		t.Fatal("Enabled is false in a build with the tag")
	}
	if err := Require(); err != nil {
		t.Fatalf("Require() = %v in a build with the tag", err)
	}
}
