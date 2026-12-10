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

import (
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// trustedCAService returns the go-xkms CA adapter the gRPC/Unix
// TrustedCAService, the embedded transport's Security().TrustedCA() and
// Security().TCGCA() serve (#1330): pkg/api/xkmsca, the one adapter the REST
// /api/v1/xkms/ca/* routes and the MCP xkms.ca.* tools serve too. Like the
// MCP wiring it resolves the CA per call, so it follows UpdateCA's rotation.
// It returns nil before a CA is adopted.
func (s *Server) trustedCAService() service.TrustedCAService {
	if s.xkmsCA == nil {
		return nil
	}
	return xkmsca.New(s.xkmsCA, s.config.IAM.SPIFFETrustDomain,
		xkmsca.WithCAResolver(func() xkmssdk.TrustedCA {
			if s.caAdapter != nil {
				if ca := s.caAdapter.getCA(); ca != nil {
					return ca
				}
			}
			return s.CA()
		}))
}
