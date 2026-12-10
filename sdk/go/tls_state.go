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

package quicbaas

import (
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// WithTLSState stores the request's TLS connection state on the context, under
// the same key go-qrdb's auth layer reads. A host that terminates TLS itself
// attaches the state with it, so go-qrdb's auth sees it without conversion.
var WithTLSState = qrdbsdk.WithTLSState

// TLSStateFromContext returns the TLS connection state stored by WithTLSState.
// It returns nil when the context carries no state, so callers fail closed.
var TLSStateFromContext = qrdbsdk.TLSStateFromContext
