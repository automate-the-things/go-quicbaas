// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package catalog

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPackageHoldsOnlyGoFiles fails for a file in the package directory that
// no build reads, such as a set-aside copy of a test file.
func TestPackageHoldsOnlyGoFiles(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the package directory: %v", err)
	}
	for _, f := range files {
		if !f.IsDir() && filepath.Ext(f.Name()) != ".go" {
			t.Errorf("%s is read by no build", f.Name())
		}
	}
}
