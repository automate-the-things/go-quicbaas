// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
)

// qrdbServicePrincipal is the node-sanctioned service principal
// (go-qrdb node.WithServicePrincipal) this server's own in-process storage
// runs as. go-qrdb authorizes every call through the embedded client like any
// caller's and refuses a context with no identity, so the server's own
// persistence -- the KV store GetKVStore returns and the workflow persistor --
// binds the principal per call through Node.ServiceContext. go-qrdb audits it
// as "qrdb-service:quicbaas" in the system tenant. A call made on behalf of an
// authenticated request through any other client never runs as it.
const qrdbServicePrincipal = "quicbaas"

// qrdbServicePrincipalGrant is the principal's whole authority: exactly the
// verbs the server's own stores, token issuance and workflow persistor call, never a
// wildcard (go-qrdb's embedded transport maps each verb to one permission).
//
//   - kv:get, kv:put, kv:delete, kv:list, kv:exists -- Get, Put, Delete,
//     List and Exists; the guarded PutIfAbsent and CompareAndSwap are
//     authorized as kv:put and CompareAndDelete as kv:delete.
//   - kv:range -- Scan.
//   - batch:execute -- ExecuteBatch.
//   - transaction:execute -- CommitIfCurrent's guarded transaction.
//   - roles:read, roles:list -- the role reads made with no caller
//     (issuerRoleClient), such as the role names a token states.
//   - permissions:resolve -- a subject's effective permissions at token
//     issuance and the application grantor gate (issuerRBACClient).
//   - vector:namespace_list, vector:namespace_info, vector:list, vector:get --
//     the vector service's boot load of its namespaces (startVector): reads
//     only. A request's vector call still runs as its caller.
var qrdbServicePrincipalGrant = []qrdbsdk.Permission{
	"kv:get",
	"kv:put",
	"kv:delete",
	"kv:list",
	"kv:range",
	"kv:exists",
	"batch:execute",
	"transaction:execute",
	qrdbsdk.PermissionRolesRead,
	qrdbsdk.PermissionRolesList,
	"permissions:resolve",
	"databases:create",
	"index:create",
	"index:query",
	"index:scan",
	"vector:namespace_list",
	"vector:namespace_info",
	"vector:list",
	"vector:get",
}

var registerQRDBServicePrincipalOnce sync.Once

// qrdbServicePrincipalOption returns the node option that configures the
// principal, registering its grant with go-qrdb first. The grant is
// process-wide and registered once, however many nodes the process builds.
func qrdbServicePrincipalOption() qrdbnode.NodeOption {
	registerQRDBServicePrincipalOnce.Do(func() {
		qrdbsdk.RegisterPermissionRoleGrant(qrdbServicePrincipal, qrdbServicePrincipalGrant...)
	})
	return qrdbnode.WithServicePrincipal(qrdbServicePrincipal)
}

// qrdbCallContext derives the context a call into the embedded client runs on
// from the caller's. Node.ServiceContext is one.
type qrdbCallContext func(ctx context.Context) (context.Context, error)

// qrdbServiceContext binds the hosted node's service principal to ctx. With
// no node there is no principal to bind, and the call is refused.
func (s *Server) qrdbServiceContext(ctx context.Context) (context.Context, error) {
	node := s.getQRDBNode()
	if node == nil {
		return nil, qrdbnode.ErrNoServicePrincipal
	}
	return node.ServiceContext(ctx)
}

// bindCallContext runs bind on ctx; a nil bind keeps the caller's context.
func bindCallContext(ctx context.Context, bind qrdbCallContext) (context.Context, error) {
	if bind == nil {
		return ctx, nil
	}
	return bind(ctx)
}
