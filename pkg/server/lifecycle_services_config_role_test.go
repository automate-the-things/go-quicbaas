//go:build !integration

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	serviceRoleTenant = "acme"
	serviceRolePath   = "/web/conf"
	serviceRoleRead   = serviceConfigResource + ":" + serviceConfigAction
)

// serviceRoleFixture is a server whose service plane is composed as in
// production, over go-qrdb's own decision point and role store.
type serviceRoleFixture struct {
	s      *Server
	node   *qrdbnode.Node
	store  *iam.IdentityStore
	config *serviceConfig
}

func newServiceRoleFixture(t *testing.T) *serviceRoleFixture {
	t.Helper()
	s, node := newABACTestServer(t, true)
	bare := grantsTestServer(t)
	s.logger, s.config = bare.logger, bare.config
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: iam.NewMemoryStorage(),
		RoleStorage: iam.NewQRDBRoleStorage(nodeRoleClient{rc: node.Client().Roles()}),
	})
	s.iamComponents = &iamComponents{identityStore: store}
	s.iamReady.Store(true)

	useFakeServiceContainers(t)
	s.opts.servicePlane = &service.ServicePlaneRuntime{Verifier: serviceplane.Keyring{"k1": manifestPublicKey(t)}}
	rt, err := s.composedServicePlaneRuntime()
	require.NoError(t, err)
	require.NotNil(t, rt)
	launcher, ok := rt.Launcher.(*containerLauncher)
	require.Truef(t, ok, "launcher = %T, want the node's container launcher", rt.Launcher)
	return &serviceRoleFixture{
		s:      s,
		node:   node,
		store:  store,
		config: &serviceConfig{launcher: launcher, svc: configTestService()},
	}
}

func serviceRoleContext(tenant string) context.Context {
	return tenantctx.WithTenant(context.Background(), tenant)
}

// createRole creates a role with no ID supplied, so its ID is not its name.
func (f *serviceRoleFixture) createRole(t *testing.T, tenant, name string, perms ...string) *iam.Role {
	t.Helper()
	role, err := f.store.CreateRole(serviceRoleContext(tenant), tenant, iam.CreateRoleOptions{Name: name, Permissions: perms})
	require.NoError(t, err)
	require.NotEmpty(t, role.ID)
	require.NotEqual(t, role.Name, role.ID)
	return role
}

// bind binds the role to the service's principal, as the rbac grant does.
func (f *serviceRoleFixture) bind(t *testing.T, name string) {
	t.Helper()
	binder := &iam.WorkloadRoleBinder{Store: f.store}
	require.NoError(t, binder.AssignRole(serviceRoleContext(serviceRoleTenant), serviceRoleTenant, configTestPrincipal, name, serviceRoleSVID(t)))
}

// authorizeRead asks the composed launcher for the service's read of path.
func (f *serviceRoleFixture) authorizeRead(t *testing.T, path string) error {
	t.Helper()
	subject, err := f.config.subject()
	require.NoError(t, err)
	return f.config.authorizeRead(serviceRoleContext(serviceRoleTenant), subject, path)
}

// serviceRoleSVID is a self-signed certificate that carries the service's
// SPIFFE ID.
func serviceRoleSVID(t *testing.T) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	san, err := url.Parse(configTestPrincipal)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: configTestPrincipal},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		URIs:         []*url.URL{san},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

// serviceRoleNextRecorder keeps the subjects it is asked about and answers err.
type serviceRoleNextRecorder struct {
	err      error
	subjects []*iam.Subject
	calls    []fakeAuthorizeCall
}

func (a *serviceRoleNextRecorder) Authorize(_ context.Context, subject *iam.Subject, resource, action string) error {
	a.subjects = append(a.subjects, subject)
	a.calls = append(a.calls, fakeAuthorizeCall{resource: resource, action: action})
	return a.err
}

// serviceRoleSubject is the subject the launcher builds, naming roles.
func serviceRoleSubject(roles ...string) *iam.Subject {
	return &iam.Subject{ID: configTestPrincipal, TenantID: serviceRoleTenant, Roles: roles}
}

// requireServiceRoleRefusal asserts err is the authorizer's own refusal and
// cannot be read as "no rule names the path".
func requireServiceRoleRefusal(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, errServiceUnenforceable)
	var rbacDenied *qrdbsdk.PermissionDeniedError
	require.Falsef(t, errors.As(err, &rbacDenied), "refusal %v carries a *qrdbsdk.PermissionDeniedError", err)
	require.False(t, noRuleNamesPath(err))
}

// TestServiceRole_ComposedLauncherReadsWithTheRoleID: the launcher the node
// composes reads a parameter for a service whose role has an ID of its own,
// decided by go-qrdb's PDP.
func TestServiceRole_ComposedLauncherReadsWithTheRoleID(t *testing.T) {
	f := newServiceRoleFixture(t)
	f.createRole(t, serviceRoleTenant, "reader", serviceRoleRead)
	f.bind(t, "reader")

	require.NoError(t, f.authorizeRead(t, serviceRolePath))
}

// TestServiceRole_PDPRefuses: the role resolves and is held, and go-qrdb's
// PDP refuses the read.
func TestServiceRole_PDPRefuses(t *testing.T) {
	t.Run("the role does not have the permission", func(t *testing.T) {
		f := newServiceRoleFixture(t)
		f.createRole(t, serviceRoleTenant, "reader", "kv:get")
		f.bind(t, "reader")
		err := f.authorizeRead(t, serviceRolePath)
		require.Truef(t, isQRDBDenial(err), "got %T %v, want the PDP's denial", err, err)
	})
	t.Run("another role of the principal has the permission", func(t *testing.T) {
		f := newServiceRoleFixture(t)
		f.createRole(t, serviceRoleTenant, "reader", "kv:get")
		f.createRole(t, serviceRoleTenant, "billing", serviceRoleRead)
		f.bind(t, "reader")
		f.bind(t, "billing")
		err := f.authorizeRead(t, serviceRolePath)
		require.Truef(t, isQRDBDenial(err), "got %T %v, want the PDP's denial", err, err)
	})
	t.Run("an attribute rule denies the path", func(t *testing.T) {
		f := newServiceRoleFixture(t)
		f.createRole(t, serviceRoleTenant, "reader", serviceRoleRead)
		f.bind(t, "reader")
		deny, err := policyToABAC(configPathPolicy("deny-conf", serviceRoleTenant, iam.EffectDeny, []string{"*"}, serviceConfigPathResource+serviceRolePath))
		require.NoError(t, err)
		require.NoError(t, f.node.ABACPolicyReloader().Reload([]*qrdbsdk.ABACPolicy{deny}))

		require.NoError(t, f.authorizeRead(t, "/web/db-url"), "a path the rule does not name")
		err = f.authorizeRead(t, serviceRolePath)
		var abacDenied *qrdbsdk.ABACPolicyDeniedError
		require.Truef(t, errors.As(err, &abacDenied), "got %T %v, want the rule's denial", err, err)
	})
}

// TestServiceRole_UnresolvedRoleRefuses: the identity store does not confirm
// that the principal holds the role, so the read is refused before the
// decision point is asked.
func TestServiceRole_UnresolvedRoleRefuses(t *testing.T) {
	bound := func(t *testing.T, f *serviceRoleFixture) {
		f.createRole(t, serviceRoleTenant, "reader", serviceRoleRead)
		f.bind(t, "reader")
	}
	cases := []struct {
		name  string
		setup func(t *testing.T, f *serviceRoleFixture)
	}{
		{"the role was revoked from the principal", func(t *testing.T, f *serviceRoleFixture) {
			bound(t, f)
			require.NoError(t, f.authorizeRead(t, serviceRolePath), "before the revoke")
			binder := &iam.WorkloadRoleBinder{Store: f.store}
			require.NoError(t, binder.RevokeRole(serviceRoleContext(serviceRoleTenant), serviceRoleTenant, configTestPrincipal, "reader"))
		}},
		{"the principal has no record", func(t *testing.T, f *serviceRoleFixture) {
			f.createRole(t, serviceRoleTenant, "reader", serviceRoleRead)
		}},
		{"the role is not in the tenant", func(t *testing.T, f *serviceRoleFixture) {
			f.createRole(t, serviceRoleTenant, "billing", serviceRoleRead)
			f.bind(t, "billing")
		}},
		{"the role is only in another tenant", func(t *testing.T, f *serviceRoleFixture) {
			f.createRole(t, "globex", "reader", serviceRoleRead)
			f.createRole(t, serviceRoleTenant, "billing", serviceRoleRead)
			f.bind(t, "billing")
		}},
		{"IAM is not ready", func(t *testing.T, f *serviceRoleFixture) {
			bound(t, f)
			f.s.iamReady.Store(false)
		}},
		{"IAM is not configured", func(t *testing.T, f *serviceRoleFixture) {
			bound(t, f)
			f.s.iamComponents = nil
		}},
		{"IAM has no identity store", func(t *testing.T, f *serviceRoleFixture) {
			bound(t, f)
			f.s.iamComponents = &iamComponents{}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceRoleFixture(t)
			tc.setup(t, f)
			requireServiceRoleRefusal(t, f.authorizeRead(t, serviceRolePath))

			next := &serviceRoleNextRecorder{}
			err := newServiceRoleAuthorizer(f.s, next).Authorize(serviceRoleContext(serviceRoleTenant), serviceRoleSubject("reader"), serviceConfigResource, serviceConfigAction)
			requireServiceRoleRefusal(t, err)
			require.Empty(t, next.calls, "the decision point was asked")
		})
	}
}

// TestServiceRole_SubjectMustNameOneRole: a subject that is nil, or does not
// name exactly one role, is refused.
func TestServiceRole_SubjectMustNameOneRole(t *testing.T) {
	f := newServiceRoleFixture(t)
	f.createRole(t, serviceRoleTenant, "reader", serviceRoleRead)
	f.createRole(t, serviceRoleTenant, "billing", serviceRoleRead)
	f.bind(t, "reader")
	f.bind(t, "billing")
	for name, subject := range map[string]*iam.Subject{
		"nil":       nil,
		"no role":   serviceRoleSubject(),
		"two roles": serviceRoleSubject("reader", "billing"),
	} {
		t.Run(name, func(t *testing.T) {
			next := &serviceRoleNextRecorder{}
			err := newServiceRoleAuthorizer(f.s, next).Authorize(serviceRoleContext(serviceRoleTenant), subject, serviceConfigResource, serviceConfigAction)
			requireServiceRoleRefusal(t, err)
			require.Empty(t, next.calls, "the decision point was asked")
		})
	}
}

// answeringRoleStorage answers every lookup of a role by name with role and
// err.
type answeringRoleStorage struct {
	iam.RoleStorage
	role *iam.Role
	err  error
}

func (s answeringRoleStorage) GetRoleByName(context.Context, string, string) (*iam.Role, error) {
	return s.role, s.err
}

// answeringUserStorage answers every lookup of a user by name with user and
// err.
type answeringUserStorage struct {
	iam.UserStorage
	user *iam.User
	err  error
}

func (s answeringUserStorage) GetUserByUsername(context.Context, string, string) (*iam.User, error) {
	return s.user, s.err
}

// TestServiceRole_LookupAnswerRefuses: a lookup that fails, answers nothing
// or answers a role with no ID refuses. A lookup that itself fails with a
// permission denial is not read as "no rule names the path".
func TestServiceRole_LookupAnswerRefuses(t *testing.T) {
	denied := &qrdbsdk.PermissionDeniedError{Resource: "roles", Action: "read", Subject: configTestPrincipal}
	role := &iam.Role{ID: "role-1", Name: "reader", TenantID: serviceRoleTenant}
	holder := &iam.User{TenantID: serviceRoleTenant, Username: configTestPrincipal, Roles: []string{"role-1"}}
	cases := []struct {
		name  string
		roles answeringRoleStorage
		users answeringUserStorage
		cause string
	}{
		{name: "the role lookup is denied", roles: answeringRoleStorage{err: denied}, users: answeringUserStorage{user: holder}, cause: denied.Error()},
		{name: "the role lookup answers nothing", users: answeringUserStorage{user: holder}},
		{name: "the user lookup is denied", roles: answeringRoleStorage{role: role}, users: answeringUserStorage{err: denied}, cause: denied.Error()},
		{name: "the user lookup answers nothing", roles: answeringRoleStorage{role: role}},
		{
			name:  "the role has no ID",
			roles: answeringRoleStorage{role: &iam.Role{Name: "reader", TenantID: serviceRoleTenant}},
			users: answeringUserStorage{user: &iam.User{TenantID: serviceRoleTenant, Username: configTestPrincipal, Roles: []string{""}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: tc.users, RoleStorage: tc.roles})
			next := &serviceRoleNextRecorder{}
			a := &serviceRoleAuthorizer{store: func() *iam.IdentityStore { return store }, next: next}
			err := a.Authorize(serviceRoleContext(serviceRoleTenant), serviceRoleSubject("reader"), serviceConfigResource, serviceConfigAction)
			requireServiceRoleRefusal(t, err)
			require.ErrorContains(t, err, tc.cause)
			require.Empty(t, next.calls, "the decision point was asked")
		})
	}
}

// TestServiceRole_NextIsAskedWithTheRoleIDOnly: the decision point is asked
// with the named role's ID and no other role, the caller's subject keeps the
// role's name, and the decision point's answer comes back unchanged.
func TestServiceRole_NextIsAskedWithTheRoleIDOnly(t *testing.T) {
	f := newServiceRoleFixture(t)
	reader := f.createRole(t, serviceRoleTenant, "reader", serviceRoleRead)
	f.createRole(t, serviceRoleTenant, "billing", serviceRoleRead)
	f.bind(t, "reader")
	f.bind(t, "billing")
	for name, answer := range map[string]error{
		"allowed": nil,
		"denied":  &qrdbsdk.PermissionDeniedError{Resource: serviceConfigResource, Action: serviceConfigAction, Subject: configTestPrincipal},
	} {
		t.Run(name, func(t *testing.T) {
			next := &serviceRoleNextRecorder{err: answer}
			subject := serviceRoleSubject("reader")
			subject.Attributes = map[string]interface{}{"slot": "a"}
			err := newServiceRoleAuthorizer(f.s, next).Authorize(serviceRoleContext(serviceRoleTenant), subject, serviceConfigResource, serviceConfigAction)
			if answer == nil {
				require.NoError(t, err)
			} else {
				require.Same(t, answer, err, "the decision point's error did not come back unchanged")
			}

			want := serviceRoleSubject("reader")
			want.Attributes = map[string]interface{}{"slot": "a"}
			require.Equal(t, want, subject, "the caller's subject changed")

			require.Equal(t, []fakeAuthorizeCall{{resource: serviceConfigResource, action: serviceConfigAction}}, next.calls)
			want.Roles = []string{reader.ID}
			require.Equal(t, want, next.subjects[0])
		})
	}
}
