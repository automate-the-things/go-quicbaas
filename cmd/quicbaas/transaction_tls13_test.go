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
	"crypto/tls"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
)

// TestTxnExecute_RefusesTLS12 proves `txn execute` refuses a server without
// TLS 1.3.
func TestTxnExecute_RefusesTLS12(t *testing.T) {
	peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	savedAddress, savedTimeout := restAddress, globalTimeout
	resetTxnState()
	t.Cleanup(func() {
		restAddress, globalTimeout = savedAddress, savedTimeout
		resetTxnState()
	})
	globalTimeout = 10 * time.Second
	txnSuccess = []rest.TransactionOp{{Type: "delete", EntityType: "user", ID: 123}}

	cmd := newTransactionCommand()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{"--rest", peer.URL, "execute"})
	peer.RequireRefused(t, cmd.Execute())
}
