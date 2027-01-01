//go:build !integration || rest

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
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// identityStoreService is a quicBaaSService that exposes an IAM identity store
// and nothing else.
type identityStoreService struct {
	service.QuicBaaS
	store *iam.IdentityStore
	err   error
}

func (s *identityStoreService) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return s.store, s.err
}

// attributeDenyFixture is an ABAC test server whose tenant "acme" holds alice
// (department finance) and bob (department eng), each granted kv, and a deny
// policy that selects the finance department by user attribute.
type attributeDenyFixture struct {
	s              *Server
	store          *iam.IdentityStore
	aliceID, bobID uint64
}

func newAttributeDenyFixture(t *testing.T) attributeDenyFixture {
	t.Helper()
	const tenant = "acme"
	s, node := newABACTestServer(t, true)

	mem := iam.NewMemoryStorage()
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	s.quicBaaSService = &identityStoreService{store: store}
	create := func(name, department string) uint64 {
		u, err := store.CreateUser(context.Background(), tenant, iam.CreateUserOptions{
			Username:   name,
			Name:       name,
			Email:      name + "@example.test",
			Attributes: map[string]string{"department": department},
			Lifecycle:  iam.LifecycleActive,
		})
		require.NoError(t, err)
		require.NotZero(t, u.ID)
		return u.ID
	}
	f := attributeDenyFixture{s: s, store: store, aliceID: create("alice", "finance"), bobID: create("bob", "eng")}

	deny := &iam.Policy{
		APIVersion: "abac.qrdb.io/v1",
		Kind:       "Policy",
		Metadata:   iam.PolicyMetadata{Name: "deny-finance", Tenant: tenant},
		Spec: iam.PolicySpec{
			Subjects: iam.SubjectSelector{Match: map[string]interface{}{"user_attrs.department": "finance"}},
			Rules: []iam.Rule{{
				Name:      "deny-finance-kv",
				Effect:    iam.EffectDeny,
				Actions:   []string{"*"},
				Resources: []string{"kv", "kv/**"},
			}},
		},
	}
	var policies []*qrdbsdk.ABACPolicy
	for _, p := range []*iam.Policy{
		abacTestPolicy("grant-alice", tenant, "alice", "kv/**", iam.EffectAllow),
		abacTestPolicy("grant-bob", tenant, "bob", "kv/**", iam.EffectAllow),
		// The gate asks kv:put on the resource "kv"; a user's token scp grants
		// nothing on its own, so bob's current grant covers it.
		abacTestPolicy("grant-bob-kv", tenant, "bob", "kv", iam.EffectAllow),
		deny,
	} {
		ap, err := policyToABAC(p)
		require.NoError(t, err)
		policies = append(policies, ap)
	}
	require.NoError(t, node.ABACPolicyReloader().Reload(policies))
	return f
}

// revokedRoleWriter is the role carol's token was minted with. The fixture
// node defines it with kv:put; her stored record no longer holds it.
const revokedRoleWriter = "kv-writer"

// revokedRoleToken returns carol's token, minted with the kv-writer role and
// kv:put before the role was revoked: her stored record holds no role, while
// the node still defines the role the token names.
func revokedRoleToken(t *testing.T, f attributeDenyFixture) *qrdbsdk.Identity {
	t.Helper()
	ctx := context.Background()
	roles := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: iam.NewMemoryStorage(),
		RoleStorage: iam.NewQRDBRoleStorage(newPlatformRoleClientResolver(newNodeBackedShardedClient(f.s.qrdbNode))),
	})
	_, err := roles.CreateRole(ctx, "acme", iam.CreateRoleOptions{
		ID: revokedRoleWriter, Name: revokedRoleWriter, Permissions: []string{"kv:put"},
	})
	require.NoError(t, err)
	carol, err := f.store.CreateUser(ctx, "acme", iam.CreateUserOptions{
		Username: "carol", Name: "carol", Email: "carol@example.test",
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	return auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "carol", TenantID: "acme",
		Roles: []string{revokedRoleWriter}, ScopePermissions: []string{"kv:put"}}, carol.ID)
}

func isQRDBDenial(err error) bool {
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	return errors.As(err, &rbacDenied) || errors.As(err, &abacDenied)
}

// newABACTestServer returns a Server holding a standalone in-memory qrdb
// node. liveReload composes the node with WithABACLiveReload so it exposes
// an ABACPolicyReloader.
func newABACTestServer(t *testing.T, liveReload bool) (*Server, *qrdbnode.Node) {
	t.Helper()
	cfg := &qrdbsdk.DaemonConfig{}
	cfg.Raft.DataDir = t.TempDir()
	cfg.Databases = []qrdbsdk.DaemonDatabaseConfig{
		{Name: "default", Engine: "mvcc", Backend: "memory"},
	}
	s := &Server{}
	var opts []qrdbnode.NodeOption
	if liveReload {
		opts = append(opts, qrdbnode.WithABACLiveReload())
	}
	opts = append(opts, s.nodeAuthorizerCapture())
	node, err := qrdbnode.NewStandaloneNode(context.Background(), cfg, nil, opts...)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, node.Close()) })

	s.setQRDBNode(node)
	return s, node
}

// abacTestPolicy applies effect to every action on resource for user in
// tenant.
func abacTestPolicy(name, tenant, user, resource string, effect iam.Effect) *iam.Policy {
	return &iam.Policy{
		APIVersion: "abac.qrdb.io/v1",
		Kind:       "Policy",
		Metadata:   iam.PolicyMetadata{Name: name, Tenant: tenant},
		Spec: iam.PolicySpec{
			Subjects: iam.SubjectSelector{Users: []string{user}},
			Rules: []iam.Rule{{
				Name:      string(effect) + "-" + user,
				Effect:    effect,
				Actions:   []string{"*"},
				Resources: []string{resource},
			}},
		},
	}
}
