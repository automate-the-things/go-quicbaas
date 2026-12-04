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

package tenantagent_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantagent"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// fakeKeys is an in-process KeyOps holding one P-256 key per key ID. It
// records every key ID it is asked to sign or verify with.
type fakeKeys struct {
	mu       sync.Mutex
	keys     map[string]*ecdsa.PrivateKey
	signed   []string
	verified []string
}

func newFakeKeys(t *testing.T, keyIDs ...string) *fakeKeys {
	t.Helper()
	f := &fakeKeys{keys: map[string]*ecdsa.PrivateKey{}}
	for _, id := range keyIDs {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		f.keys[id] = k
	}
	return f
}

func (f *fakeKeys) Sign(_ context.Context, keyID string, input []byte, hashAlgorithm string, preHashed bool) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signed = append(f.signed, keyID)
	k, ok := f.keys[keyID]
	if !ok {
		return nil, fmt.Errorf("unknown key %q", keyID)
	}
	if hashAlgorithm != tenantagent.HashAlgorithm || preHashed {
		return nil, fmt.Errorf("unexpected hash %q prehashed=%v", hashAlgorithm, preHashed)
	}
	digest := sha256.Sum256(input)
	return ecdsa.SignASN1(rand.Reader, k, digest[:])
}

func (f *fakeKeys) Verify(_ context.Context, keyID string, input, signature []byte, hashAlgorithm string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verified = append(f.verified, keyID)
	k, ok := f.keys[keyID]
	if !ok {
		return false, fmt.Errorf("unknown key %q", keyID)
	}
	if hashAlgorithm != tenantagent.HashAlgorithm {
		return false, fmt.Errorf("unexpected hash %q", hashAlgorithm)
	}
	digest := sha256.Sum256(input)
	return ecdsa.VerifyASN1(&k.PublicKey, digest[:], signature), nil
}

func (f *fakeKeys) seen() (signed, verified []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.signed), slices.Clone(f.verified)
}

// newCert returns a self-signed certificate naming commonName.
func newCert(t *testing.T, commonName string) *x509.Certificate {
	t.Helper()
	return sharedTestCA(t).issue(t, commonName)
}

// testCA is a certificate authority tests issue Tenant Agent certificates
// from.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

var (
	sharedCAOnce sync.Once
	sharedCA     *testCA
	sharedCAErr  error
)

// sharedTestCA returns the one CA every fixture's tenants trust.
func sharedTestCA(t *testing.T) *testCA {
	t.Helper()
	ca, err := loadSharedCA()
	if err != nil {
		t.Fatalf("create shared CA: %v", err)
	}
	return ca
}

func loadSharedCA() (*testCA, error) {
	sharedCAOnce.Do(func() { sharedCA, sharedCAErr = createTestCA("tenant-ca") })
	return sharedCA, sharedCAErr
}

// testTenantCA is the fixtures' TenantCA: every tenant trusts the shared CA.
func testTenantCA(context.Context, string) (*x509.CertPool, error) {
	ca, err := loadSharedCA()
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	return pool, nil
}

// newTestCA returns a new self-signed CA, trusted by no fixture.
func newTestCA(t *testing.T) *testCA {
	t.Helper()
	ca, err := createTestCA("other-ca")
	if err != nil {
		t.Fatalf("create CA: %v", err)
	}
	return ca
}

func randomSerial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 64))
}

func createTestCA(commonName string) (*testCA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(48 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &testCA{cert: cert, key: key}, nil
}

// issue returns a client-auth leaf certificate naming commonName, signed by
// the CA.
func (ca *testCA) issue(t *testing.T, commonName string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	serial, err := randomSerial()
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return cert
}

// newSelfSignedCert returns a self-signed certificate naming commonName,
// chained to no CA.
func newSelfSignedCert(t *testing.T, commonName string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	serial, err := randomSerial()
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return cert
}

type fixture struct {
	svc      *tenantagent.Service
	identity *iam.IdentityStore
	memory   *iam.MemoryStorage
	catalog  orchestration.AgentCatalogStore
	store    orchestration.TenantAgentStore
	keys     *fakeKeys
}

// newFixture builds a Service over real in-memory stores, with lead-1 and
// coder-1 in the catalog of every tenant named.
func newFixture(t *testing.T, tenants ...string) *fixture {
	t.Helper()
	memory := iam.NewMemoryStorage()
	f := &fixture{
		identity: iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: memory, RoleStorage: memory}),
		memory:   memory,
		catalog:  orchestration.NewInMemoryAgentCatalogStore(),
		store:    orchestration.NewInMemoryTenantAgentStore(),
	}
	keyIDs := make([]string, 0, len(tenants))
	for _, tenant := range tenants {
		keyIDs = append(keyIDs, tenantagent.SigningKeyFor(tenant))
		addAgents(t, f.catalog, tenant)
	}
	f.keys = newFakeKeys(t, keyIDs...)
	f.svc = f.newService(t, f.store)
	return f
}

func (f *fixture) newService(t *testing.T, store orchestration.TenantAgentStore) *tenantagent.Service {
	t.Helper()
	svc, err := tenantagent.New(tenantagent.Options{Catalog: f.catalog, Store: store, Identity: f.identity, Keys: f.keys, TenantCA: testTenantCA})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return svc
}

func addAgents(t *testing.T, catalog orchestration.AgentCatalogStore, tenant string) {
	t.Helper()
	ctx := context.Background()
	lead := &orchestration.Agent{ID: "lead-1", Name: "Lead", Roles: []orchestration.AgentRole{orchestration.AgentRoleLead}, Backend: "codex", Model: "gpt-5.5"}
	coder := &orchestration.Agent{ID: "coder-1", Name: "Coder", Roles: []orchestration.AgentRole{orchestration.AgentRoleCoding}, Backend: "codex", Model: "gpt-5.5"}
	for _, agent := range []*orchestration.Agent{lead, coder} {
		if err := catalog.CreateAgent(ctx, tenant, agent); err != nil {
			t.Fatalf("CreateAgent(%s, %s) error = %v", tenant, agent.ID, err)
		}
	}
}

func addPool(t *testing.T, catalog orchestration.AgentCatalogStore, tenant, id string, agents ...string) {
	t.Helper()
	if err := catalog.CreatePool(context.Background(), tenant, &orchestration.AgentPool{ID: id, Name: id, Agents: agents}); err != nil {
		t.Fatalf("CreatePool(%s) error = %v", id, err)
	}
}

// userExists reports whether tenant has an iam user named username.
func (f *fixture) userExists(t *testing.T, tenant, username string) bool {
	t.Helper()
	user, err := f.memory.GetUserByUsername(context.Background(), tenant, username)
	return err == nil && user != nil
}

func TestAppoint_TheFirstTenantAgentOfAutomateTheThings(t *testing.T) {
	t.Parallel()

	const tenant = "automatethethings"
	f := newFixture(t, tenant)
	ctx := context.Background()

	record, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{
		Agent:       orchestration.AgentRefTo("lead-1"),
		Certificate: newCert(t, "tenant-agent-automatethethings"),
	})
	if err != nil {
		t.Fatalf("Appoint() error = %v", err)
	}
	if record.TenantID != tenant || record.Principal != "tenant-agent-automatethethings" ||
		record.SigningKeyID != "tenant-agent-signing-automatethethings" || record.Agent != orchestration.AgentRefTo("lead-1") {
		t.Fatalf("record = %+v", record)
	}

	user, err := f.memory.GetUserByUsername(ctx, tenant, "tenant-agent-automatethethings")
	if err != nil {
		t.Fatalf("GetUserByUsername() error = %v", err)
	}
	if want := []string{iam.TenantAgentRoleID(tenant)}; !slices.Equal(user.Roles, want) {
		t.Fatalf("user roles = %v, want %v", user.Roles, want)
	}

	payload := []byte("the first Tenant Agent signs")
	keyID, sig, err := f.svc.Sign(ctx, tenant, tenantagent.PurposePlan, payload)
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	if keyID != "tenant-agent-signing-automatethethings" {
		t.Fatalf("Sign() key = %q", keyID)
	}
	if err := f.svc.Verify(ctx, tenant, tenantagent.PurposePlan, keyID, payload, sig); err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	if err := f.svc.Verify(ctx, tenant, tenantagent.PurposePlan, keyID, []byte("tampered"), sig); !errors.Is(err, tenantagent.ErrBadSignature) {
		t.Fatalf("Verify(tampered) error = %v, want ErrBadSignature", err)
	}
	signed, verified := f.keys.seen()
	for _, id := range append(signed, verified...) {
		if id != keyID {
			t.Fatalf("key ops saw key %q, want only %q", id, keyID)
		}
	}
	if len(signed) != 1 || len(verified) != 2 {
		t.Fatalf("key ops signed %v and verified %v", signed, verified)
	}
}

func TestAppoint_RequiresALeadCapableAgent(t *testing.T) {
	t.Parallel()

	const tenant = "tenant-a"
	tests := []struct {
		name    string
		ref     orchestration.AgentRef
		pool    []string
		wantErr error
	}{
		{name: "coding agent", ref: orchestration.AgentRefTo("coder-1"), wantErr: tenantagent.ErrNotLeadCapable},
		{name: "pool with a coding member", ref: orchestration.AgentRef{PoolID: "mixed"}, pool: []string{"lead-1", "coder-1"}, wantErr: tenantagent.ErrNotLeadCapable},
		{name: "unknown agent", ref: orchestration.AgentRefTo("ghost"), wantErr: orchestration.ErrAgentUnknown},
		{name: "unknown pool", ref: orchestration.AgentRef{PoolID: "ghosts"}, wantErr: orchestration.ErrAgentPoolUnknown},
		{name: "pool of leads", ref: orchestration.AgentRef{PoolID: "leads"}, pool: []string{"lead-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newFixture(t, tenant)
			if tt.pool != nil {
				addPool(t, f.catalog, tenant, tt.ref.PoolID, tt.pool...)
			}
			record, err := f.svc.Appoint(context.Background(), tenant, tenantagent.AppointRequest{
				Agent:       tt.ref,
				Certificate: newCert(t, "tenant-agent-a"),
			})
			if tt.wantErr == nil {
				if err != nil || record.Agent != tt.ref {
					t.Fatalf("Appoint() = %+v, %v", record, err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Appoint() error = %v, want %v", err, tt.wantErr)
			}
			if f.userExists(t, tenant, "tenant-agent-a") {
				t.Fatal("a refused appointment enrolled a principal")
			}
			if _, err := f.store.GetTenantAgent(context.Background(), tenant); !errors.Is(err, orchestration.ErrTenantAgentUnknown) {
				t.Fatalf("a refused appointment stored a record: %v", err)
			}
		})
	}
}

func TestAppoint_OnePerTenant(t *testing.T) {
	t.Parallel()

	const tenant = "tenant-a"
	f := newFixture(t, tenant)
	ctx := context.Background()

	firstCert := newCert(t, "tenant-agent-a")
	first, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: firstCert})
	if err != nil {
		t.Fatalf("Appoint() error = %v", err)
	}

	_, err = f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: newCert(t, "tenant-agent-usurper")})
	if !errors.Is(err, orchestration.ErrTenantAgentExists) {
		t.Fatalf("second Appoint() error = %v, want ErrTenantAgentExists", err)
	}
	if f.userExists(t, tenant, "tenant-agent-usurper") {
		t.Fatal("the refused second appointment enrolled its principal")
	}
	held, err := f.svc.Get(ctx, tenant)
	if err != nil || *held != *first {
		t.Fatalf("record after refusal = %+v, %v; want %+v", held, err, first)
	}

	addPool(t, f.catalog, tenant, "leads", "lead-1")
	again, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRef{PoolID: "leads"}, Certificate: firstCert})
	if err != nil {
		t.Fatalf("re-Appoint() error = %v", err)
	}
	if again.Agent.PoolID != "leads" || again.Principal != "tenant-agent-a" || !again.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("re-appointment = %+v, first = %+v", again, first)
	}
	if !f.userExists(t, tenant, "tenant-agent-a") {
		t.Fatal("re-appointment lost the principal")
	}
}

// rendezvousCreateStore holds every CreateTenantAgent until release is closed
// (or 5 s pass), announcing each arrival on arrived first, so two concurrent
// appointments meet at the create.
type rendezvousCreateStore struct {
	orchestration.TenantAgentStore
	arrived chan struct{}
	release chan struct{}
}

func (s *rendezvousCreateStore) CreateTenantAgent(ctx context.Context, tenantID string, agent *orchestration.TenantAgent) error {
	s.arrived <- struct{}{}
	select {
	case <-s.release:
	case <-time.After(5 * time.Second):
	}
	return s.TenantAgentStore.CreateTenantAgent(ctx, tenantID, agent)
}

func TestAppoint_ConcurrentSameCertificateKeepsThePrincipal(t *testing.T) {
	t.Parallel()

	const tenant = "tenant-a"
	f := newFixture(t, tenant)
	store := &rendezvousCreateStore{
		TenantAgentStore: f.store,
		arrived:          make(chan struct{}, 8),
		release:          make(chan struct{}),
	}
	svc := f.newService(t, store)
	ctx := context.Background()
	cert := newCert(t, "tenant-agent-a")

	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: cert})
			errs <- err
		}()
	}
	for range 2 {
		select {
		case <-store.arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("the two appointments never met at the create")
		}
	}
	close(store.release)
	for range 2 {
		if err := <-errs; err != nil {
			t.Errorf("Appoint() error = %v", err)
		}
	}

	if !f.userExists(t, tenant, "tenant-agent-a") {
		t.Errorf("the appointed principal was revoked")
	}
	if held, err := f.svc.Get(ctx, tenant); err != nil || held.Principal != "tenant-agent-a" {
		t.Errorf("Get() = %+v, %v; want principal tenant-agent-a", held, err)
	}
	if _, _, err := f.svc.Sign(ctx, tenant, tenantagent.PurposePlan, []byte("x")); err != nil {
		t.Errorf("Sign() error = %v", err)
	}
}

func TestAppoint_RefusesBadInput(t *testing.T) {
	t.Parallel()

	const tenant = "tenant-a"
	f := newFixture(t, tenant)
	ctx := context.Background()
	lead := orchestration.AgentRefTo("lead-1")

	if _, err := f.svc.Appoint(ctx, " ", tenantagent.AppointRequest{Agent: lead, Certificate: newCert(t, "tenant-agent-a")}); !errors.Is(err, tenantagent.ErrTenantRequired) {
		t.Fatalf("empty tenant error = %v, want ErrTenantRequired", err)
	}

	var invalid *orchestration.InputValidationError
	if _, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Certificate: newCert(t, "tenant-agent-a")}); !errors.As(err, &invalid) {
		t.Fatalf("zero agent ref error = %v, want *InputValidationError", err)
	}
	if _, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: lead}); !errors.As(err, &invalid) || invalid.Field != "certificate" {
		t.Fatalf("nil certificate error = %v, want *InputValidationError on certificate", err)
	}

	session := newCert(t, "tenant-agent-session")
	if _, err := f.identity.EnrollAgentSessionIdentity(ctx, tenant, session); err != nil {
		t.Fatalf("EnrollAgentSessionIdentity() error = %v", err)
	}
	var notTA *iam.NotATenantAgentIdentityError
	if _, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: lead, Certificate: session}); !errors.As(err, &notTA) {
		t.Fatalf("session principal error = %v, want *iam.NotATenantAgentIdentityError", err)
	}

	if _, err := f.store.GetTenantAgent(ctx, tenant); !errors.Is(err, orchestration.ErrTenantAgentUnknown) {
		t.Fatalf("refused appointments stored a record: %v", err)
	}
	if f.userExists(t, tenant, "tenant-agent-a") {
		t.Fatal("refused appointments enrolled a principal")
	}
}

func TestTenantsAreIsolated(t *testing.T) {
	t.Parallel()

	f := newFixture(t, "tenant-a", "tenant-b")
	ctx := context.Background()
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		if _, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{
			Agent:       orchestration.AgentRefTo("lead-1"),
			Certificate: newCert(t, "tenant-agent-"+tenant),
		}); err != nil {
			t.Fatalf("Appoint(%s) error = %v", tenant, err)
		}
	}
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		got, err := f.svc.Get(ctx, tenant)
		if err != nil || got.TenantID != tenant || got.Principal != "tenant-agent-"+tenant || got.SigningKeyID != tenantagent.SigningKeyFor(tenant) {
			t.Fatalf("Get(%s) = %+v, %v", tenant, got, err)
		}
	}

	payload := []byte("payload")
	_, sigA, err := f.svc.Sign(ctx, "tenant-a", tenantagent.PurposePlan, payload)
	if err != nil {
		t.Fatalf("Sign(tenant-a) error = %v", err)
	}

	scoped := map[string]context.Context{
		"orchestration": orchestration.ContextWithTenant(ctx, "tenant-b"),
		"tenantctx":     tenantctx.WithTenant(ctx, "tenant-b"),
	}
	for name, bctx := range scoped {
		_, appointErr := f.svc.Appoint(bctx, "tenant-a", tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: newCert(t, "tenant-agent-a")})
		_, getErr := f.svc.Get(bctx, "tenant-a")
		_, _, signErr := f.svc.Sign(bctx, "tenant-a", tenantagent.PurposePlan, payload)
		checks := map[string]error{
			"appoint": appointErr,
			"get":     getErr,
			"retire":  f.svc.Retire(bctx, "tenant-a"),
			"sign":    signErr,
			"verify":  f.svc.Verify(bctx, "tenant-a", tenantagent.PurposePlan, tenantagent.SigningKeyFor("tenant-a"), payload, sigA),
		}
		for op, err := range checks {
			if !errors.Is(err, tenantagent.ErrWrongTenant) {
				t.Errorf("%s via %s context error = %v, want ErrWrongTenant", op, name, err)
			}
		}
	}
	if got, err := f.svc.Get(ctx, "tenant-a"); err != nil || got.Principal != "tenant-agent-tenant-a" {
		t.Fatalf("tenant-a after foreign calls = %+v, %v", got, err)
	}

	_, verifiedBefore := f.keys.seen()
	if err := f.svc.Verify(ctx, "tenant-a", tenantagent.PurposePlan, tenantagent.SigningKeyFor("tenant-b"), payload, sigA); !errors.Is(err, tenantagent.ErrForeignKey) {
		t.Fatalf("Verify with tenant-b's key error = %v, want ErrForeignKey", err)
	}
	if _, verifiedAfter := f.keys.seen(); len(verifiedAfter) != len(verifiedBefore) {
		t.Fatalf("a foreign key reached the key ops: %v", verifiedAfter)
	}

	_, sigB, err := f.svc.Sign(ctx, "tenant-b", tenantagent.PurposePlan, payload)
	if err != nil {
		t.Fatalf("Sign(tenant-b) error = %v", err)
	}
	if err := f.svc.Verify(ctx, "tenant-a", tenantagent.PurposePlan, tenantagent.SigningKeyFor("tenant-a"), payload, sigB); !errors.Is(err, tenantagent.ErrBadSignature) {
		t.Fatalf("tenant-b's signature under tenant-a's key error = %v, want ErrBadSignature", err)
	}

	only := newFixture(t)
	addAgents(t, only.catalog, "tenant-b")
	if _, err := only.svc.Appoint(ctx, "tenant-a", tenantagent.AppointRequest{
		Agent:       orchestration.AgentRefTo("lead-1"),
		Certificate: newCert(t, "tenant-agent-a"),
	}); !errors.Is(err, orchestration.ErrAgentUnknown) {
		t.Fatalf("Appoint of tenant-b's agent in tenant-a error = %v, want ErrAgentUnknown", err)
	}
}

func TestRetire(t *testing.T) {
	t.Parallel()

	const tenant = "tenant-a"
	f := newFixture(t, tenant)
	ctx := context.Background()
	if _, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: newCert(t, "tenant-agent-a")}); err != nil {
		t.Fatalf("Appoint() error = %v", err)
	}

	if err := f.svc.Retire(ctx, tenant); err != nil {
		t.Fatalf("Retire() error = %v", err)
	}
	if _, err := f.svc.Get(ctx, tenant); !errors.Is(err, orchestration.ErrTenantAgentUnknown) {
		t.Fatalf("Get() after Retire error = %v, want ErrTenantAgentUnknown", err)
	}
	if f.userExists(t, tenant, "tenant-agent-a") {
		t.Fatal("Retire left the principal")
	}
	if err := f.svc.Retire(ctx, tenant); err != nil {
		t.Fatalf("second Retire() error = %v, want nil", err)
	}
	if _, _, err := f.svc.Sign(ctx, tenant, tenantagent.PurposePlan, []byte("x")); !errors.Is(err, tenantagent.ErrNotAppointed) {
		t.Fatalf("Sign() after Retire error = %v, want ErrNotAppointed", err)
	}
}

// failingCreateStore is a TenantAgentStore whose every create fails.
type failingCreateStore struct {
	orchestration.TenantAgentStore
}

var errCreateFailed = errors.New("create failed")

func (failingCreateStore) CreateTenantAgent(context.Context, string, *orchestration.TenantAgent) error {
	return errCreateFailed
}

func TestAppoint_RevokesThePrincipalWhenTheWriteFails(t *testing.T) {
	t.Parallel()

	const tenant = "tenant-a"
	f := newFixture(t, tenant)
	svc := f.newService(t, failingCreateStore{TenantAgentStore: f.store})

	_, err := svc.Appoint(context.Background(), tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: newCert(t, "tenant-agent-a")})
	if !errors.Is(err, errCreateFailed) {
		t.Fatalf("Appoint() error = %v, want the create error", err)
	}
	if f.userExists(t, tenant, "tenant-agent-a") {
		t.Fatal("a failed appointment left its principal enrolled")
	}
}

// interleavingEnroller runs during() inside enrollment, before the identity
// is enrolled, and records every revocation.
type interleavingEnroller struct {
	tenantagent.IdentityEnroller
	during  func(ctx context.Context, tenant string)
	mu      sync.Mutex
	revoked []string
}

func (e *interleavingEnroller) EnrollTenantAgentIdentity(ctx context.Context, tenant string, cert *x509.Certificate) (*iam.User, error) {
	if e.during != nil {
		e.during(ctx, tenant)
	}
	return e.IdentityEnroller.EnrollTenantAgentIdentity(ctx, tenant, cert)
}

func (e *interleavingEnroller) RevokeTenantAgentIdentity(ctx context.Context, tenant, username string) error {
	e.mu.Lock()
	e.revoked = append(e.revoked, username)
	e.mu.Unlock()
	return e.IdentityEnroller.RevokeTenantAgentIdentity(ctx, tenant, username)
}

func TestAppoint_RetireDuringEnrollmentLeavesNoLiveIdentity(t *testing.T) {
	t.Parallel()
	const tenant, cn = "tenant-a", "tenant-agent-a"

	t.Run("retire waits for the enrollment", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, tenant)
		enroller := &interleavingEnroller{IdentityEnroller: f.identity}
		svc, err := tenantagent.New(tenantagent.Options{Catalog: f.catalog, Store: f.store, Identity: enroller, Keys: f.keys, TenantCA: testTenantCA, Now: time.Now})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		var retireErr error
		enroller.during = func(ctx context.Context, tenant string) { retireErr = svc.Retire(ctx, tenant) }

		held, err := svc.Appoint(context.Background(), tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: newCert(t, cn)})
		if err != nil {
			t.Fatalf("Appoint() error = %v", err)
		}
		if !errors.Is(retireErr, orchestration.ErrTenantAgentEnrolling) {
			t.Fatalf("Retire() during enrollment error = %v, want ErrTenantAgentEnrolling", retireErr)
		}
		if held.State != orchestration.TenantAgentActive || held.Principal != cn {
			t.Fatalf("Appoint() = %+v, want the active appointment", held)
		}
		if !f.userExists(t, tenant, cn) || len(enroller.revoked) != 0 {
			t.Fatalf("the appointed principal was revoked: %v", enroller.revoked)
		}
		if _, _, err := svc.Sign(context.Background(), tenant, tenantagent.PurposePlan, []byte("x")); err != nil {
			t.Fatalf("Sign() error = %v", err)
		}
	})

	t.Run("a taken-over enrollment is revoked", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, tenant)
		enroller := &interleavingEnroller{IdentityEnroller: f.identity}
		enroller.during = func(ctx context.Context, tenant string) {
			if err := f.store.DeleteTenantAgent(ctx, tenant); err != nil {
				t.Errorf("DeleteTenantAgent() error = %v", err)
			}
		}
		svc, err := tenantagent.New(tenantagent.Options{Catalog: f.catalog, Store: f.store, Identity: enroller, Keys: f.keys, TenantCA: testTenantCA})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}

		_, err = svc.Appoint(context.Background(), tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: newCert(t, cn)})
		if !errors.Is(err, orchestration.ErrTenantAgentClaimLost) {
			t.Fatalf("Appoint() error = %v, want ErrTenantAgentClaimLost", err)
		}
		if len(enroller.revoked) != 1 || enroller.revoked[0] != cn {
			t.Fatalf("revoked = %v, want the enrolled principal", enroller.revoked)
		}
		if f.userExists(t, tenant, cn) {
			t.Fatal("a lost appointment left its principal enrolled")
		}
		if _, err := f.store.GetTenantAgent(context.Background(), tenant); !errors.Is(err, orchestration.ErrTenantAgentUnknown) {
			t.Fatalf("GetTenantAgent() error = %v, want no record", err)
		}
	})
}

func TestSign_RefusesAnAppointmentThatIsNotActive(t *testing.T) {
	t.Parallel()

	const tenant = "tenant-a"
	f := newFixture(t, tenant)
	ctx := context.Background()
	if err := f.store.CreateTenantAgent(ctx, tenant, &orchestration.TenantAgent{
		Agent: orchestration.AgentRefTo("lead-1"), Principal: "tenant-agent-a", SigningKeyID: tenantagent.SigningKeyFor(tenant),
		State: orchestration.TenantAgentEnrolling, ClaimID: "claim-1",
	}); err != nil {
		t.Fatalf("CreateTenantAgent() error = %v", err)
	}
	if _, _, err := f.svc.Sign(ctx, tenant, tenantagent.PurposePlan, []byte("x")); !errors.Is(err, tenantagent.ErrNotAppointed) {
		t.Fatalf("Sign() error = %v, want ErrNotAppointed", err)
	}
	if signed, _ := f.keys.seen(); len(signed) != 0 {
		t.Fatalf("signed with %v while enrolling", signed)
	}
}

// staleReadStore returns a deterministic stale read: its first
// GetTenantAgent reads the record, then lets after change it, then returns
// what it read before the change.
type staleReadStore struct {
	orchestration.TenantAgentStore
	once  sync.Once
	after func(ctx context.Context, tenant string)
}

func (s *staleReadStore) GetTenantAgent(ctx context.Context, tenant string) (*orchestration.TenantAgent, error) {
	held, err := s.TenantAgentStore.GetTenantAgent(ctx, tenant)
	s.once.Do(func() { s.after(ctx, tenant) })
	return held, err
}

func TestAppoint_ReappointmentKeepsANewerActivation(t *testing.T) {
	t.Parallel()

	const tenant, cn = "tenant-a", "tenant-agent-a"
	f := newFixture(t, tenant)
	ctx := context.Background()
	cert := newCert(t, cn)
	if err := f.store.CreateTenantAgent(ctx, tenant, &orchestration.TenantAgent{
		Agent: orchestration.AgentRefTo("lead-1"), Principal: cn, SigningKeyID: tenantagent.SigningKeyFor(tenant),
		CertThumbprint: tenantagent.CertThumbprint(cert),
		State:          orchestration.TenantAgentEnrolling, ClaimID: "claim-a",
	}); err != nil {
		t.Fatalf("CreateTenantAgent() error = %v", err)
	}
	if _, err := f.identity.EnrollTenantAgentIdentity(ctx, tenant, cert); err != nil {
		t.Fatalf("EnrollTenantAgentIdentity() error = %v", err)
	}
	store := &staleReadStore{TenantAgentStore: f.store, after: func(ctx context.Context, tenant string) {
		if _, err := f.store.ActivateTenantAgent(ctx, tenant, "claim-a"); err != nil {
			t.Errorf("ActivateTenantAgent() error = %v", err)
		}
	}}
	svc := f.newService(t, store)

	if _, err := svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: cert}); err != nil {
		t.Fatalf("Appoint() error = %v", err)
	}
	got, err := f.store.GetTenantAgent(ctx, tenant)
	if err != nil {
		t.Fatalf("GetTenantAgent() error = %v", err)
	}
	if got.State != orchestration.TenantAgentActive {
		t.Fatalf("state = %q, want %q: re-appointment undid the activation", got.State, orchestration.TenantAgentActive)
	}
	if _, _, err := f.svc.Sign(ctx, tenant, tenantagent.PurposePlan, []byte("x")); err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
}

func TestAppoint_ReappointmentDoesNotUndoARetirement(t *testing.T) {
	t.Parallel()

	const tenant, cn = "tenant-a", "tenant-agent-a"
	f := newFixture(t, tenant)
	ctx := context.Background()
	cert := newCert(t, cn)
	if _, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: cert}); err != nil {
		t.Fatalf("Appoint() error = %v", err)
	}
	store := &staleReadStore{TenantAgentStore: f.store, after: func(ctx context.Context, tenant string) {
		if _, err := f.store.BeginRetireTenantAgent(ctx, tenant, time.Time{}); err != nil {
			t.Errorf("BeginRetireTenantAgent() error = %v", err)
		}
	}}
	svc := f.newService(t, store)

	if _, err := svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: cert}); !errors.Is(err, orchestration.ErrTenantAgentExists) {
		t.Fatalf("Appoint() during retirement error = %v, want ErrTenantAgentExists", err)
	}
	got, err := f.store.GetTenantAgent(ctx, tenant)
	if err != nil {
		t.Fatalf("GetTenantAgent() error = %v", err)
	}
	if got.State != orchestration.TenantAgentRetiring {
		t.Fatalf("state = %q, want %q: re-appointment undid the retirement", got.State, orchestration.TenantAgentRetiring)
	}
	if err := f.svc.Retire(ctx, tenant); err != nil {
		t.Fatalf("Retire() error = %v", err)
	}
	if _, err := f.store.GetTenantAgent(ctx, tenant); !errors.Is(err, orchestration.ErrTenantAgentUnknown) {
		t.Fatalf("GetTenantAgent() after Retire error = %v, want no record", err)
	}
}

func TestRetire_TakesOverAnAbandonedEnrollment(t *testing.T) {
	t.Parallel()

	const tenant = "tenant-a"
	f := newFixture(t, tenant)
	ctx := context.Background()
	if err := f.store.CreateTenantAgent(ctx, tenant, &orchestration.TenantAgent{
		Agent: orchestration.AgentRefTo("lead-1"), Principal: "tenant-agent-a", SigningKeyID: tenantagent.SigningKeyFor(tenant),
		State: orchestration.TenantAgentEnrolling, ClaimID: "claim-1",
	}); err != nil {
		t.Fatalf("CreateTenantAgent() error = %v", err)
	}
	later := func() time.Time { return time.Now().Add(time.Hour) }
	svc, err := tenantagent.New(tenantagent.Options{Catalog: f.catalog, Store: f.store, Identity: f.identity, Keys: f.keys, TenantCA: testTenantCA, Now: later})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := svc.Retire(ctx, tenant); err != nil {
		t.Fatalf("Retire() error = %v", err)
	}
	if _, err := f.store.GetTenantAgent(ctx, tenant); !errors.Is(err, orchestration.ErrTenantAgentUnknown) {
		t.Fatalf("GetTenantAgent() error = %v, want the abandoned record retired", err)
	}
}

func TestNew_RequiresEveryDependency(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	full := tenantagent.Options{Catalog: f.catalog, Store: f.store, Identity: f.identity, Keys: f.keys, TenantCA: testTenantCA}
	tests := map[string]func(o *tenantagent.Options){
		"catalog":   func(o *tenantagent.Options) { o.Catalog = nil },
		"store":     func(o *tenantagent.Options) { o.Store = nil },
		"identity":  func(o *tenantagent.Options) { o.Identity = nil },
		"keys":      func(o *tenantagent.Options) { o.Keys = nil },
		"tenant_ca": func(o *tenantagent.Options) { o.TenantCA = nil },
	}
	for name, drop := range tests {
		opts := full
		drop(&opts)
		if svc, err := tenantagent.New(opts); !errors.Is(err, tenantagent.ErrNotConfigured) || svc != nil {
			t.Errorf("New() without %s = %v, %v; want ErrNotConfigured", name, svc, err)
		}
	}
	if _, err := tenantagent.New(full); err != nil {
		t.Fatalf("New() with every dependency error = %v", err)
	}
}

// boundThumbprints returns the principal's bound SPKI thumbprint and the
// record's CertThumbprint.
func (f *fixture) boundThumbprints(t *testing.T, tenant, cn string) (user, record string) {
	t.Helper()
	u, err := f.memory.GetUserByUsername(context.Background(), tenant, cn)
	if err != nil || u == nil || len(u.CertBindings) != 1 {
		t.Fatalf("GetUserByUsername(%q) = %+v, %v; want one binding", cn, u, err)
	}
	held, err := f.svc.Get(context.Background(), tenant)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	return u.CertBindings[0].Thumbprint, held.CertThumbprint
}

func TestAppoint_RefusesACertificateNotFromTheTenantCA(t *testing.T) {
	t.Parallel()
	const tenant, cn = "tenant-a", "tenant-agent-a"
	f := newFixture(t, tenant)
	ctx := context.Background()
	for name, cert := range map[string]*x509.Certificate{
		"self-signed": newSelfSignedCert(t, cn),
		"other CA":    newTestCA(t).issue(t, cn),
	} {
		_, err := f.svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: cert})
		if !errors.Is(err, tenantagent.ErrUntrustedCertificate) {
			t.Fatalf("Appoint(%s) error = %v, want ErrUntrustedCertificate", name, err)
		}
	}
	if f.userExists(t, tenant, cn) {
		t.Fatal("an untrusted certificate enrolled its principal")
	}
	if _, err := f.svc.Get(ctx, tenant); !errors.Is(err, orchestration.ErrTenantAgentUnknown) {
		t.Fatalf("Get() error = %v, want ErrTenantAgentUnknown", err)
	}
}

func appointFirst(t *testing.T, f *fixture, tenant, cn string) *x509.Certificate {
	t.Helper()
	cert := newCert(t, cn)
	if _, err := f.svc.Appoint(context.Background(), tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: cert}); err != nil {
		t.Fatalf("Appoint() error = %v", err)
	}
	return cert
}

func TestAppoint_ReappointmentRefusesAnUntrustedCertificate(t *testing.T) {
	t.Parallel()
	const tenant, cn = "tenant-a", "tenant-agent-a"
	f := newFixture(t, tenant)
	want := tenantagent.CertThumbprint(appointFirst(t, f, tenant, cn))
	_, err := f.svc.Appoint(context.Background(), tenant, tenantagent.AppointRequest{
		Agent: orchestration.AgentRefTo("lead-1"), Certificate: newSelfSignedCert(t, cn), Rotate: true,
	})
	if !errors.Is(err, tenantagent.ErrUntrustedCertificate) {
		t.Fatalf("re-Appoint(self-signed) error = %v, want ErrUntrustedCertificate", err)
	}
	if user, record := f.boundThumbprints(t, tenant, cn); user != want || record != want {
		t.Fatalf("bound = %q, record = %q; want %q", user, record, want)
	}
}

func TestAppoint_ReappointmentRefusesAChangedCertificateWithoutRotate(t *testing.T) {
	t.Parallel()
	const tenant, cn = "tenant-a", "tenant-agent-a"
	f := newFixture(t, tenant)
	want := tenantagent.CertThumbprint(appointFirst(t, f, tenant, cn))
	_, err := f.svc.Appoint(context.Background(), tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: newCert(t, cn)})
	if !errors.Is(err, tenantagent.ErrCertificateChanged) {
		t.Fatalf("re-Appoint(new cert) error = %v, want ErrCertificateChanged", err)
	}
	if user, record := f.boundThumbprints(t, tenant, cn); user != want || record != want {
		t.Fatalf("bound = %q, record = %q; want %q", user, record, want)
	}
}

func TestAppoint_RotateReplacesTheBoundCertificate(t *testing.T) {
	t.Parallel()
	const tenant, cn = "tenant-a", "tenant-agent-a"
	f := newFixture(t, tenant)
	appointFirst(t, f, tenant, cn)
	next := newCert(t, cn)
	if _, err := f.svc.Appoint(context.Background(), tenant, tenantagent.AppointRequest{
		Agent: orchestration.AgentRefTo("lead-1"), Certificate: next, Rotate: true,
	}); err != nil {
		t.Fatalf("re-Appoint(rotate) error = %v", err)
	}
	want := tenantagent.CertThumbprint(next)
	if user, record := f.boundThumbprints(t, tenant, cn); user != want || record != want {
		t.Fatalf("bound = %q, record = %q; want %q", user, record, want)
	}
}

func TestSign_IsDomainSeparated(t *testing.T) {
	t.Parallel()
	const tenant = "tenant-a"
	f := newFixture(t, tenant)
	ctx := context.Background()
	appointFirst(t, f, tenant, "tenant-agent-a")
	payload := []byte("payload")
	keyID, sig, err := f.svc.Sign(ctx, tenant, tenantagent.PurposePlan, payload)
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	if err := f.svc.Verify(ctx, tenant, tenantagent.PurposePlan, keyID, payload, sig); err != nil {
		t.Fatalf("Verify(plan) error = %v", err)
	}
	for _, p := range []tenantagent.Purpose{tenantagent.PurposeOwnerReport, tenantagent.PurposeTriage} {
		if err := f.svc.Verify(ctx, tenant, p, keyID, payload, sig); !errors.Is(err, tenantagent.ErrBadSignature) {
			t.Fatalf("Verify(%s) error = %v, want ErrBadSignature", p, err)
		}
	}
	if ok, err := f.keys.Verify(ctx, keyID, payload, sig, tenantagent.HashAlgorithm); err != nil || ok {
		t.Fatalf("bare payload verify = %v, %v; want false", ok, err)
	}
	signedBefore, verifiedBefore := f.keys.seen()
	if _, _, err := f.svc.Sign(ctx, tenant, tenantagent.Purpose("other"), payload); !errors.Is(err, tenantagent.ErrUnknownPurpose) {
		t.Fatalf("Sign(other) error = %v, want ErrUnknownPurpose", err)
	}
	if err := f.svc.Verify(ctx, tenant, tenantagent.Purpose("other"), keyID, payload, sig); !errors.Is(err, tenantagent.ErrUnknownPurpose) {
		t.Fatalf("Verify(other) error = %v, want ErrUnknownPurpose", err)
	}
	if signed, verified := f.keys.seen(); len(signed) != len(signedBefore) || len(verified) != len(verifiedBefore) {
		t.Fatal("an unknown purpose reached a key operation")
	}
}

// failAfterEnroll runs the real enrollment and then reports a failure.
type failAfterEnroll struct {
	*iam.IdentityStore
}

var errEnrollFailed = errors.New("enrollment failed after writing")

func (e failAfterEnroll) EnrollTenantAgentIdentity(ctx context.Context, tenant string, cert *x509.Certificate) (*iam.User, error) {
	if _, err := e.IdentityStore.EnrollTenantAgentIdentity(ctx, tenant, cert); err != nil {
		return nil, err
	}
	return nil, errEnrollFailed
}

func TestAppoint_FailedEnrollmentRevokesThePrincipal(t *testing.T) {
	t.Parallel()
	const tenant, cn = "tenant-a", "tenant-agent-a"
	f := newFixture(t, tenant)
	ctx := context.Background()
	svc, err := tenantagent.New(tenantagent.Options{Catalog: f.catalog, Store: f.store, Identity: failAfterEnroll{f.identity}, Keys: f.keys, TenantCA: testTenantCA})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if _, err := svc.Appoint(ctx, tenant, tenantagent.AppointRequest{Agent: orchestration.AgentRefTo("lead-1"), Certificate: newCert(t, cn)}); !errors.Is(err, errEnrollFailed) {
		t.Fatalf("Appoint() error = %v, want errEnrollFailed", err)
	}
	if f.userExists(t, tenant, cn) {
		t.Fatal("the failed enrollment left its principal enrolled")
	}
	if _, err := f.svc.Get(ctx, tenant); !errors.Is(err, orchestration.ErrTenantAgentUnknown) {
		t.Fatalf("Get() error = %v, want ErrTenantAgentUnknown", err)
	}
}
