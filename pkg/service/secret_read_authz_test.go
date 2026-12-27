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

package service

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// secretReadAuthz answers every check with err and records what was asked.
type secretReadAuthz struct {
	err   error
	asked []string
}

func (a *secretReadAuthz) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	tenantID, err := tenantctx.FromContext(ctx, "test.Authorize")
	if err != nil {
		return err
	}
	a.asked = append(a.asked, identity.Subject+" "+resource+":"+action+" in "+tenantID)
	return a.err
}
