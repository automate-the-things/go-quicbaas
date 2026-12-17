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
	"path/filepath"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
)

func TestControlPlaneHost(t *testing.T) {
	cases := map[string]string{
		"https://control.example.test:8443":  "control.example.test",
		"https://control.example.test:8443/": "control.example.test",
		"control.example.test:8443":          "control.example.test",
		"control.example.test":               "control.example.test",
		"https://127.0.0.1:8443/api":         "127.0.0.1",
		"[::1]:8443":                         "::1",
		"":                                   "",
	}
	for in, want := range cases {
		if got := controlPlaneHost(in); got != want {
			t.Errorf("controlPlaneHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildNodeLinkServerTLS_MissingFilesAreErrors(t *testing.T) {
	dir := t.TempDir()
	_, _, err := buildNodeLinkServerTLS(&fleet.Config{
		ServerAddr:   "https://control.example.test:8443",
		NodeCertFile: filepath.Join(dir, "node.crt"),
		NodeKeyFile:  filepath.Join(dir, "node.key"),
		ServerCAFile: filepath.Join(dir, "ca.pem"),
	})
	if err == nil {
		t.Fatal("buildNodeLinkServerTLS with no certificate files returned no error")
	}
}
