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

// InProcessPrincipalError reports a call carrying a principal on a client
// that checks no caller. Such a call belongs on the node's own client.
type InProcessPrincipalError struct {
	// Subject is the principal the call carried.
	Subject string
}

// Error implements error.
func (e *InProcessPrincipalError) Error() string {
	return "in-process qrdb client: refused a call carrying principal " + e.Subject
}

// webAuthnInProcessTransport carries only the services a tenant's passkey
// store uses. Every other capability of the embedded transport behind it is
// out of reach.
type webAuthnInProcessTransport struct {
	transport.Transport
	transport.GuardedKVClient
	transport.IndexClient
	transport.MVCCClient
	transport.TransactionClient
	transport.BatchClient
	transport.UserClient
	transport.UserAuthFactorClient
}

// newWebAuthnInProcessClient returns the client the WebAuthn factory runs
// calls without a caller on (iam.WebAuthnFactoryParams.InProcessQRDB), or nil
// when there is no node or it is sealed.
//
// An invitee registering a passkey has no session, and the registration of
// the credential index has no context at all. On the node's client both run as
// the service principal, which lives in the system tenant and is refused every
// other one. This client reaches the node's services with no caller check, so
// it is handed to the factory alone, and it refuses a call that carries a
// principal.
func newWebAuthnInProcessClient(node *qrdbnode.Node) (*qrdbsdk.Client, error) {
	if node == nil {
		return nil, nil
	}
	svcs := node.Services()
	users, factors := node.UserService(), node.UserAuthFactorService()
	if svcs == nil || svcs.KV == nil || svcs.Admin == nil || svcs.Index == nil ||
		users == nil || factors == nil {
		return nil, nil
	}
	opts := []qrdbembedded.Option{
		qrdbembedded.WithIndexService(svcs.Index),
		qrdbembedded.WithUserService(users),
		qrdbembedded.WithUserAuthFactorService(factors),
		qrdbembedded.WithContextBinder(refusePrincipal),
	}
	if svcs.MVCC != nil {
		opts = append(opts, qrdbembedded.WithMVCCService(svcs.MVCC))
	}
	if svcs.Transaction != nil {
		opts = append(opts, qrdbembedded.WithTransactionService(svcs.Transaction))
	}
	if svcs.Batch != nil {
		opts = append(opts, qrdbembedded.WithBatchService(svcs.Batch))
	}
	tr, err := qrdbembedded.New(svcs.KV, svcs.Admin, opts...)
	if err != nil {
		return nil, err
	}
	return qrdbsdk.NewClient(&webAuthnInProcessTransport{
		Transport:            tr,
		GuardedKVClient:      tr,
		IndexClient:          tr,
		MVCCClient:           tr,
		TransactionClient:    tr,
		BatchClient:          tr,
		UserClient:           tr,
		UserAuthFactorClient: tr,
	})
}

// refusePrincipal refuses a context carrying a principal.
func refusePrincipal(ctx context.Context) (context.Context, error) {
	if id := qrdbsdk.IdentityFromContext(ctx); id != nil {
		return nil, &InProcessPrincipalError{Subject: id.Subject}
	}
	return ctx, nil
}
