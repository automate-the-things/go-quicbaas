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
	"context"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// trustedCAService returns the go-xkms CA adapter every transport serves:
// the REST /api/v1/xkms/ca/* routes, the MCP xkms.ca.* tools and the embedded
// transport's Security().TrustedCA() (#1330). The adapter lives in the
// untagged pkg/api/xkmsca, so a build without the rest tag still serves
// the CA. It returns nil before a CA is adopted. Each operation resolves the
// CA again through CA(), under the lock UpdateCA replaces it under, so an
// adapter wired before a rotation never serves the retired CA. A tenant-bound
// issuance that would stamp a service-kind SPIFFE identity is refused.
func (s *Server) trustedCAService() service.TrustedCAService {
	ca := s.CA()
	if ca == nil {
		return nil
	}
	return xkmsca.New(ca, s.config.IAM.SPIFFETrustDomain,
		xkmsca.RefuseServiceKind(),
		xkmsca.WithAudit(serverAuditSource{s}),
		xkmsca.WithCAResolver(func() xkmssdk.TrustedCA { return s.CA() }))
}

// serverAuditSource yields the audit log of the node's service facade,
// resolved per call: a CA adapter built before the facade still audits once
// the facade exists.
type serverAuditSource struct{ s *Server }

// GetAuditLogger implements service.AuditLoggerSource. It returns no logger
// until the facade is built or when it yields none.
func (a serverAuditSource) GetAuditLogger(ctx context.Context) (iam.AuditLogger, error) {
	a.s.mu.RLock()
	svc := a.s.quicBaaSService
	a.s.mu.RUnlock()
	source, ok := svc.(service.AuditLoggerSource)
	if !ok || source == nil {
		return nil, nil
	}
	return source.GetAuditLogger(ctx)
}
