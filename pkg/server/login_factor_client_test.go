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
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// countingFactorGetter answers GetAuthFactor with one factor and counts the
// calls; every other method is the nil embedded interface's.
type countingFactorGetter struct {
	qrdbtransport.UserAuthFactorClient
	calls int
}

func (c *countingFactorGetter) GetAuthFactor(_ context.Context, req *qrdbtransport.AuthFactorGetRequest) (*qrdbtransport.AuthFactorGetResponse, error) {
	c.calls++
	return &qrdbtransport.AuthFactorGetResponse{Factor: qrdbtransport.AuthFactorRecord{ID: req.FactorID, UserID: 7}}, nil
}

// The login factor read falls back to the embedded client when the context
// names no tenant, and when the node has no ceremony client for the tenant.
func TestLoginFactorClient_FallsBackToTheEmbeddedClient(t *testing.T) {
	var asked []string
	for name, ctx := range map[string]context.Context{
		"no tenant":          context.Background(),
		"no ceremony client": qrdbsdk.ContextWithTenant(context.Background(), "acme"),
	} {
		t.Run(name, func(t *testing.T) {
			embedded := &countingFactorGetter{}
			client := &loginFactorClient{
				UserAuthFactorClient: embedded,
				ceremony: func(tenantID string) *qrdbsdk.Client {
					asked = append(asked, tenantID)
					return nil
				},
			}
			resp, err := client.GetAuthFactor(ctx, &qrdbtransport.AuthFactorGetRequest{FactorID: "factor-1"})
			if err != nil {
				t.Fatalf("GetAuthFactor: %v", err)
			}
			if resp.Factor.UserID != 7 || embedded.calls != 1 {
				t.Fatalf("resp = %+v, embedded calls = %d; want the embedded client's answer", resp, embedded.calls)
			}
		})
	}
	if len(asked) != 1 || asked[0] != "acme" {
		t.Fatalf("ceremony client asked for %v, want only the context's tenant acme", asked)
	}
}
