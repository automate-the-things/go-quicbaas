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

package iam

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
)

// TestWebAuthnServiceFactory_CallerNeverReachesTheNodeStores pins the limit
// of the node's own stores: only a ceremony with no caller on its context
// runs on them, for the tenant it names. A ceremony a caller drives runs on
// the embedded client as that caller, whatever tenant it names.
func TestWebAuthnServiceFactory_CallerNeverReachesTheNodeStores(t *testing.T) {
	embedded, own := &qrdbsdk.Client{}, &qrdbsdk.Client{}
	var asked []string
	f := &WebAuthnServiceFactory{params: WebAuthnFactoryParams{
		QRDB: embedded,
		ServiceQRDB: func(tenantID string) *qrdbsdk.Client {
			asked = append(asked, tenantID)
			return own
		},
	}}

	cache, client := f.cacheFor(context.Background(), "acme")
	assert.Same(t, own, client, "a ceremony no caller is behind runs on the node's stores")
	assert.Same(t, &f.ownServices, cache)
	assert.Equal(t, []string{"acme"}, asked, "the node's stores are asked for the ceremony's tenant")

	caller := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "mallory", TenantID: "acme"})
	cache, client = f.cacheFor(caller, "acme")
	assert.Same(t, embedded, client, "a caller's ceremony runs on the embedded client")
	assert.Same(t, &f.services, cache)
	assert.Equal(t, []string{"acme"}, asked, "a caller's ceremony never asks for the node's stores")
}

// TestWebAuthnServiceFactory_NoNodeStoresKeepsTheEmbeddedClient pins that
// a factory without the node's stores, or while they are down, keeps every
// ceremony on the embedded client.
func TestWebAuthnServiceFactory_NoNodeStoresKeepsTheEmbeddedClient(t *testing.T) {
	embedded := &qrdbsdk.Client{}
	f := &WebAuthnServiceFactory{params: WebAuthnFactoryParams{QRDB: embedded}}
	_, client := f.cacheFor(context.Background(), "acme")
	assert.Same(t, embedded, client)

	f.params.ServiceQRDB = func(string) *qrdbsdk.Client { return nil }
	cache, client := f.cacheFor(context.Background(), "acme")
	assert.Same(t, embedded, client)
	assert.Same(t, &f.services, cache)
}
