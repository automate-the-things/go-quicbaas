//go:build rest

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

// secretReadAuthorizer is what the service layer asks before it reads a
// secret a caller named: the node authorizer the REST server consults.
func (s *Server) secretReadAuthorizer() qrdbsdk.Authorizer {
	return &restBarrierScopeAuthorizer{server: s}
}
