//go:build !rest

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

package server

import qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

// secretReadAuthorizer returns none in a build without REST: an authenticated
// caller is then refused, and only an in-process caller may name a secret.
func (s *Server) secretReadAuthorizer() qrdbsdk.Authorizer {
	return nil
}
