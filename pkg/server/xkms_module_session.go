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
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// xkmsModuleMaxRefreshTTL is the longest refresh lifetime the hosted xkms
// login module accepts: go-xkms keeps a revoked refresh family's tombstone
// for 24 hours and refuses to build its token issuer with a longer refresh
// lifetime, which would leave the module without WebAuthn or PIV login.
const xkmsModuleMaxRefreshTTL = 24 * time.Hour

// xkmsModuleSessionOptions builds the session options of the hosted xkms
// login module from quicbaas config, so its tokens carry the same issuer
// and lifetimes as the OIDC provider's and its login rate is the operator's.
// The refresh lifetime is capped at xkmsModuleMaxRefreshTTL: a longer OIDC
// refresh lifetime (the default is seven days) gives the module's refresh
// tokens the cap instead.
func (s *Server) xkmsModuleSessionOptions() *xkmssdk.ServiceModuleSessionOptions {
	return &xkmssdk.ServiceModuleSessionOptions{
		Issuer:          issuerURLFromConfig(s.config),
		AccessTTL:       s.config.Auth.OIDCAccessTokenTTL(),
		RefreshTTL:      min(s.config.Auth.OIDCRefreshTokenTTL(), xkmsModuleMaxRefreshTTL),
		LoginRatePerMin: s.config.IAM.LoginRatePerMin,
	}
}
