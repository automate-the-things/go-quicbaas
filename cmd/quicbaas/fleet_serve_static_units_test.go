//go:build linux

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
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
)

// TestFleetServe_StaticSetRefusedUntilServed: a node whose configuration names
// a static set does not start without it, and leaves its work dir untouched.
func TestFleetServe_StaticSetRefusedUntilServed(t *testing.T) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	key := strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})))
	body := "static_units:\n  path: /usr/share/quicbaas/static\n  id: node-role\n  trust: |\n    " +
		strings.ReplaceAll(key, "\n", "\n    ") + "\n"

	workDir := filepath.Join(t.TempDir(), "work")
	err = runFleetServe(servePluginHostCommand(t, workDir, body), nil)
	var refused *fleet.StaticUnitsConfigError
	if !errors.As(err, &refused) || !errors.Is(err, fleet.ErrStaticUnitsNotServed) {
		t.Fatalf("err = %v; want *fleet.StaticUnitsConfigError with fleet.ErrStaticUnitsNotServed", err)
	}
	if !strings.Contains(err.Error(), "static_units.path") {
		t.Fatalf("err = %v; want it to name static_units.path", err)
	}
	if _, err := os.Stat(workDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat work dir = %v; want it not created", err)
	}
}
