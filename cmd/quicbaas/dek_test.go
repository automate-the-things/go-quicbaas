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

// Package main: command-handler coverage for dek.go.
package main

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureCmd returns a bare cobra command writing to buf, for runners
// that print through cmd.OutOrStdout().
func captureCmd(buf *bytes.Buffer) *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetOut(buf)
	return cmd
}

// TestNewDEKCommand_OnlyTenantTree pins the retirement of the
// path-addressed DEK verbs: the go-qrdb tenant keyring is the only tree.
func TestNewDEKCommand_OnlyTenantTree(t *testing.T) {
	cmd := newDEKCommand()
	assert.Equal(t, "dek", cmd.Name())

	var names []string
	for _, c := range cmd.Commands() {
		names = append(names, c.Name())
	}
	assert.Equal(t, []string{"tenant"}, names)
	require.NotNil(t, cmd.PersistentFlags().Lookup("output"),
		"the dek group keeps its --output persistent flag")
}

// TestNewKMSCommand_HasNoDEKChild pins the removal of the deprecated
// `kms dek` alias.
func TestNewKMSCommand_HasNoDEKChild(t *testing.T) {
	for _, c := range newKMSCommand().Commands() {
		assert.NotEqual(t, "dek", c.Name(), "kms must not mount a dek child")
	}
}
