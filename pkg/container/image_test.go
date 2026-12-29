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

package container

import (
	"testing"
)

const pushTestDigest = "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestRegistryHost(t *testing.T) {
	cases := map[string]string{
		"198.51.100.50:3000/jeremyhahn/w:1":            "198.51.100.50:3000",
		"registry.example.com/o/w:1":                   "registry.example.com",
		"localhost/w:1":                                "localhost",
		"quicbaas-software-factory-worker:0.11.0":      "docker.io",
		"library/alpine:3":                             "docker.io",
		"reg.example:3000/o/w:1@" + pushTestDigest:     "reg.example:3000",
		"quicbaas-software-factory-worker@" + testHash: "docker.io",
	}
	for image, want := range cases {
		if got := RegistryHost(image); got != want {
			t.Errorf("RegistryHost(%q) = %q, want %q", image, got, want)
		}
	}
}

const testHash = "sha256:" + "9999999999999999999999999999999999999999999999999999999999999999"
