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

//go:build quicbaas_signal

package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
)

// TestSignalBridgeStatusRefusesADamagedAccount: a bot with no account has a
// status, and one whose account cannot be read is an error instead of "not
// registered".
func TestSignalBridgeStatusRefusesADamagedAccount(t *testing.T) {
	statePath := t.TempDir()
	config := filepath.Join(t.TempDir(), "bot.yaml")
	require.NoError(t, os.WriteFile(config, fmt.Appendf(nil, `botIdentity: "+15551234567"
goSignalURL: "https://signal.invalid"
quicbaasAddr: "quicbaas.invalid:9000"
tenantID: "tenant-a"
authMode: "implicit"
serviceAccount: "bot"
statePath: %q
`, statePath), 0o600))
	status := func() error {
		cmd := newSignalBridgeStatusCmd()
		cmd.SetArgs([]string{"--config", config})
		cmd.SilenceUsage = true
		return cmd.Execute()
	}
	require.NoError(t, status())

	store, err := signalbridge.NewFileStateStore(statePath)
	require.NoError(t, err)
	require.NoError(t, store.SaveAccount(&signalbridge.SignalAccount{ACI: "aci"}))
	require.NoError(t, store.Close())
	require.NoError(t, status())

	require.NoError(t, filepath.WalkDir(statePath, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		return os.WriteFile(path, []byte("{damaged"), 0o600)
	}))
	require.True(t, signalbridge.IsKind(status(), signalbridge.ErrKindStorage))
}
