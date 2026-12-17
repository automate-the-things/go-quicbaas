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
	"fmt"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// caFleetNodeCertIssuer issues fleet node identities from the CA the server
// holds when the join is answered, so the binding does not depend on the CA
// being up before the orchestration KV.
type caFleetNodeCertIssuer struct {
	ca func() xkmssdk.TrustedCA
}

// IssueFleetNodeCertificate implements service.FleetNodeCertIssuer. With no
// CA the join is refused; no identity is issued without one.
func (i caFleetNodeCertIssuer) IssueFleetNodeCertificate(ctx context.Context, req *service.FleetNodeCertificateRequest) (*service.IssuedFleetNodeCertificate, error) {
	issuer, err := service.NewXKMSFleetNodeCertIssuer(i.ca())
	if err != nil {
		return nil, fmt.Errorf("fleet node join: certificate issuer: %w", err)
	}
	return issuer.IssueFleetNodeCertificate(ctx, req)
}

// bindFleetNodeJoin binds the facade's fleet node join service to the
// tenant-routed KV and the server's CA. A facade that serves no join is left
// alone.
func bindFleetNodeJoin(svc any, kv interfaces.KVStore, ca func() xkmssdk.TrustedCA, spiffeTrustDomain string) error {
	provider, ok := svc.(service.FleetNodeJoinProvider)
	if !ok {
		return nil
	}
	binder, ok := provider.FleetNodeJoin().(service.FleetNodeJoinBinder)
	if !ok {
		return nil
	}
	return binder.BindFleetNodeJoin(kv, caFleetNodeCertIssuer{ca: ca}, spiffeTrustDomain)
}
