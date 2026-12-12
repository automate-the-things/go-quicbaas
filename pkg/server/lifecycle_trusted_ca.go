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

// trustedCAService returns the go-xkms CA adapter every transport serves:
// the REST /api/v1/xkms/ca/* routes, the MCP xkms.ca.* tools and the embedded
// transport's Security().TrustedCA() (#1330). The adapter lives in the
// untagged pkg/api/xkmsca, so a build without the rest tag still serves
// the CA. It returns nil before a CA is adopted.
func (s *Server) trustedCAService() service.TrustedCAService {
	if s.xkmsCA == nil {
		return nil
	}
	// The same adapter, options and resolver as the MCP CA tools, so gRPC,
	// Unix and embedded refuse service-kind issuance and an unbound tenant
	// and follow a CA rotation as MCP and REST do.
	return xkmsca.New(s.xkmsCA, s.config.IAM.SPIFFETrustDomain,
		xkmsca.RefuseServiceKind(),
		xkmsca.WithCAResolver(s.currentTrustedCA))
}

// currentTrustedCA resolves the CA the adapters serve per call: the CA
// adapter's current CA, so UpdateCA's rotation is followed, else the
// server's adopted CA.
func (s *Server) currentTrustedCA() xkmssdk.TrustedCA {
	if s.caAdapter != nil {
		if ca := s.caAdapter.getCA(); ca != nil {
			return ca
		}
	}
	return s.CA()
}
