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
	"errors"
	"testing"
)

func TestParseSandboxNetwork(t *testing.T) {
	t.Parallel()

	t.Run("EmptyResolvesToTheIsolatedDefault", func(t *testing.T) {
		t.Parallel()
		got, err := ParseSandboxNetwork("")
		if err != nil {
			t.Fatalf("ParseSandboxNetwork(\"\") error = %v", err)
		}
		if got != SandboxNetworkBridge {
			t.Errorf("default network = %q, want %q", got, SandboxNetworkBridge)
		}
		if !got.IsolatesHost() {
			t.Error("the default network must isolate the host network namespace")
		}
	})

	t.Run("NamedModesAndCustomNetworks", func(t *testing.T) {
		t.Parallel()
		cases := map[string]SandboxNetwork{
			"bridge":            SandboxNetworkBridge,
			"none":              SandboxNetworkNone,
			"host":              SandboxNetworkHost,
			"  bridge  ":        SandboxNetworkBridge,
			"quicbaas-agents":   SandboxNetwork("quicbaas-agents"),
			"agents_net.v1":     SandboxNetwork("agents_net.v1"),
			"0123456789abcdef0": SandboxNetwork("0123456789abcdef0"),
		}
		for input, want := range cases {
			got, err := ParseSandboxNetwork(input)
			if err != nil {
				t.Fatalf("ParseSandboxNetwork(%q) error = %v", input, err)
			}
			if got != want {
				t.Errorf("ParseSandboxNetwork(%q) = %q, want %q", input, got, want)
			}
		}
	})

	t.Run("InvalidNamesAreRejected", func(t *testing.T) {
		t.Parallel()
		for _, input := range []string{
			"-leading-dash",
			"_leading-underscore",
			"has space",
			"--privileged",
			"container:other",
			"net;rm -rf /",
			"net\n--privileged",
		} {
			got, err := ParseSandboxNetwork(input)
			var validErr *InputValidationError
			if !errors.As(err, &validErr) {
				t.Fatalf("ParseSandboxNetwork(%q): expected InputValidationError, got %T: %v", input, err, err)
			}
			// A rejected value must still resolve to the safe default, never
			// to the caller's string.
			if got != SandboxNetworkDefault {
				t.Errorf("ParseSandboxNetwork(%q) = %q on error, want %q", input, got, SandboxNetworkDefault)
			}
		}
	})

	t.Run("OnlyHostSharesTheHostNamespace", func(t *testing.T) {
		t.Parallel()
		if SandboxNetworkHost.IsolatesHost() {
			t.Error("host networking must not report host isolation")
		}
		for _, n := range []SandboxNetwork{SandboxNetworkBridge, SandboxNetworkNone, SandboxNetwork("custom")} {
			if !n.IsolatesHost() {
				t.Errorf("%q must report host isolation", n)
			}
		}
	})
}
