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

import "testing"

// TestParseImageList: untagged and blank lines of an image listing are dropped.
func TestParseImageList(t *testing.T) {
	got := parseImageList("worker:0.11.0\n<none>:<none>\n\n  worker:0.10.0  \n")
	if len(got) != 2 || got[0] != "worker:0.11.0" || got[1] != "worker:0.10.0" {
		t.Fatalf("parseImageList = %v", got)
	}
}
