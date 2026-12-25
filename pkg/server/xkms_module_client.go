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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	qrdbembedded "github.com/jeremyhahn/go-qrdb/sdk/go/transport/embedded"
)

// certHolderLookup resolves the user a certificate is bound to, in the tenant
// the context binds.
type certHolderLookup interface {
	GetUserByCertThumbprint(ctx context.Context, thumbprint string) (*transport.User, error)
}

// xkmsModuleTransport is the transport of the go-qrdb client the go-xkms
// module holds: the node's own embedded transport, except for one call.
//
// Certificate login looks the certificate's holder up in the tenant the
// certificate names before anybody is authenticated, so no caller is behind
// the call. On the node's transport it would run as the service principal,
// which lives in the system tenant and is refused every other one. go-xkms's
// own daemon answers this lookup from the node's in-process user service
// (auth.NewQRDBServiceUserStore), and so does holders here.
type xkmsModuleTransport struct {
	*qrdbembedded.Transport
	holders certHolderLookup
}

var (
	_ transport.Transport  = (*xkmsModuleTransport)(nil)
	_ transport.UserClient = (*xkmsModuleTransport)(nil)
)

// GetUserByCertThumbprint answers a lookup without a principal, in a tenant
// the context binds explicitly, from the in-process user service, which
// confines it to that tenant. A call carrying a principal is checked as that
// principal, and one with no tenant bound runs as every other call without a
// caller does; both take the node's transport.
func (t *xkmsModuleTransport) GetUserByCertThumbprint(ctx context.Context, thumbprint string) (*transport.User, error) {
	if qrdbsdk.IdentityFromContext(ctx) == nil {
		if _, bound := qrdbsdk.TenantFromContext(ctx); bound {
			return t.holders.GetUserByCertThumbprint(ctx, thumbprint)
		}
	}
	return t.Transport.GetUserByCertThumbprint(ctx, thumbprint)
}

// xkmsModuleQRDBClient returns the go-qrdb client the go-xkms module works
// on, resolved on each call, or nil while the node is absent or sealed. It is
// the node's client with the certificate-holder lookup of
// xkmsModuleTransport. When that lookup cannot be composed the node's own
// client is returned, which refuses it in a tenant other than the system one.
func (s *Server) xkmsModuleQRDBClient() *qrdbsdk.Client {
	node := s.getQRDBNode()
	if node == nil {
		return nil
	}
	client := node.Client()
	if client == nil {
		return nil
	}
	own, ok := client.Users().(*qrdbembedded.Transport)
	if !ok {
		return client
	}
	holders := newCertHolderLookup(node)
	if holders == nil {
		return client
	}
	module, err := qrdbsdk.NewClient(&xkmsModuleTransport{Transport: own, holders: holders})
	if err != nil {
		return client
	}
	return module
}

// xkmsModuleServiceContext is the context the go-xkms module's own storage
// calls run on (xkmssdk.WithServiceModuleServiceContext): its refresh-token
// records, its relying party's user calls and its datastore, all of which
// live in the system tenant.
//
// The certificate-login route binds its whole request to the tenant the
// certificate names (apimodule.NewCertLoginTenantModule), and the module
// stores a refresh record before anybody is authenticated. In that tenant
// the call would run as the service principal and be refused; the record is
// the platform's, so a call without a principal is bound to the system
// tenant, where the service principal lives and holds only its own grants. A
// call carrying a principal keeps it and its tenant.
func xkmsModuleServiceContext(ctx context.Context) (context.Context, error) {
	if qrdbsdk.IdentityFromContext(ctx) != nil {
		return ctx, nil
	}
	return qrdbsdk.ContextWithTenant(ctx, qrdbsdk.SystemTenantID), nil
}

// newCertHolderLookup returns the certificate-holder lookup over node's
// in-process user service, or nil while the node is sealed.
//
// The transport behind it checks no caller, so it never leaves this file and
// is held as an interface of the one call it serves. It carries the user and
// the user-auth-factor service; the key-value and admin services are there
// because the transport cannot be built without them, and no call reaches
// them.
func newCertHolderLookup(node *qrdbnode.Node) certHolderLookup {
	svcs := node.Services()
	users, factors := node.UserService(), node.UserAuthFactorService()
	if svcs == nil || users == nil || factors == nil {
		return nil
	}
	tr, err := qrdbembedded.New(svcs.KV, svcs.Admin,
		qrdbembedded.WithUserService(users),
		qrdbembedded.WithUserAuthFactorService(factors),
	)
	if err != nil {
		return nil
	}
	return tr
}
