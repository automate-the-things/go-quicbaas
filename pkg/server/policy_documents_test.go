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
	"encoding/json"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/admission"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/tenantpolicy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// policyDocsNopLogger is a no-op interfaces.Logger.
type policyDocsNopLogger struct{}

func (l *policyDocsNopLogger) Debug(string, ...any)                                {}
func (l *policyDocsNopLogger) Debugf(string, ...interface{})                       {}
func (l *policyDocsNopLogger) Info(string, ...any)                                 {}
func (l *policyDocsNopLogger) Infof(string, ...interface{})                        {}
func (l *policyDocsNopLogger) Warn(string, ...any)                                 {}
func (l *policyDocsNopLogger) Warnf(string, ...interface{})                        {}
func (l *policyDocsNopLogger) Error(string, ...any)                                {}
func (l *policyDocsNopLogger) Errorf(string, ...interface{})                       {}
func (l *policyDocsNopLogger) Fatal(string)                                        {}
func (l *policyDocsNopLogger) Fatalf(string, ...interface{})                       {}
func (l *policyDocsNopLogger) WithField(string, interface{}) interfaces.Logger     { return l }
func (l *policyDocsNopLogger) WithFields(map[string]interface{}) interfaces.Logger { return l }
func (l *policyDocsNopLogger) WithError(error) interfaces.Logger                   { return l }

// policyDocsKMSForTest builds a real software-backed KMS manager.
func policyDocsKMSForTest(t *testing.T) *kms.KMSService {
	t.Helper()
	dbxkms.Reset()
	t.Cleanup(dbxkms.Reset)

	keyStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	certStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	softwareBackend, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{KeyStorage: keyStorage})
	require.NoError(t, err)
	serviceBackend, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     softwareBackend,
		CertStorage: certStorage,
	})
	require.NoError(t, err)
	require.NoError(t, dbxkms.Initialize(&dbxkms.Config{
		DefaultBackend: "software",
		Backends:       map[string]xkmssdk.ServiceBackend{"software": serviceBackend},
		Logger:         &policyDocsNopLogger{},
	}))
	backend, err := kms.NewXKMSBackend(&kms.XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &policyDocsNopLogger{},
	})
	require.NoError(t, err)
	registry := kms.NewBackendRegistry(nil)
	require.NoError(t, registry.Register("software", backend, 100))
	manager, err := kms.NewKMSService(&kms.KMSServiceOptions{Registry: registry})
	require.NoError(t, err)
	return manager
}

func TestKmsKeyProvisioner_RealKMS(t *testing.T) {
	manager := policyDocsKMSForTest(t)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	keyID := xkmssign.DefaultKeyFor("acme")
	p := kmsKeyProvisioner{kms: manager}

	_, err := manager.GetKey(ctx, keyID)
	require.Error(t, err, "the key starts absent")

	require.NoError(t, p.EnsureKey(ctx, "acme"), "an absent key is generated")
	_, err = manager.GetKey(ctx, keyID)
	require.NoError(t, err, "the generated key is found")

	require.NoError(t, p.EnsureKey(ctx, "acme"), "an existing key is kept")
}

// A re-signed policy after its key is rotated is signed with the rotated
// generation, which its envelope records; the envelope signed before the
// rotation still verifies with the generation it names.
func TestPolicyKeyOps_ResignAfterRotationUsesCurrentGeneration(t *testing.T) {
	manager := policyDocsKMSForTest(t)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	require.NoError(t, kmsKeyProvisioner{kms: manager}.EnsureKey(ctx, "acme"))
	adapter, err := xkmssign.New(policyKeyOps{MemoryCryptoManager: crypto.NewMemoryCryptoManager(manager), kms: manager}, nil)
	require.NoError(t, err)
	baseID := xkmssign.DefaultKeyFor("acme")
	payload := []byte(`{"kind":"intake"}`)

	firstID, firstSig, err := adapter.Sign(ctx, "acme", payload)
	require.NoError(t, err)
	require.Equal(t, baseID, firstID, "generation 1 is the bare key ID")

	_, err = manager.RotateKey(ctx, baseID)
	require.NoError(t, err)

	secondID, secondSig, err := adapter.Sign(ctx, "acme", payload)
	require.NoError(t, err)
	require.Equal(t, xkmssign.VersionedKeyID(baseID, 2), secondID, "the re-signed envelope names the rotated generation")

	require.NoError(t, adapter.Verify(ctx, "acme", secondID, payload, secondSig))
	require.NoError(t, adapter.Verify(ctx, "acme", firstID, payload, firstSig), "the older envelope verifies with its generation")
	require.Error(t, adapter.Verify(ctx, "acme", firstID, payload, secondSig), "the rotated signature is not the original key's")
	require.Error(t, adapter.Verify(ctx, "acme", secondID, payload, firstSig), "the original signature is not the rotated key's")
}

// Orchestration's tenant policy provider verifies a document signed after the
// tenant's key was rotated.
func TestTenantPolicyProvider_VerifiesAfterRotation(t *testing.T) {
	manager := policyDocsKMSForTest(t)
	stores := oneStoreResolver{kv: qrdbsdk.NewMemoryKVStore()}
	svc, err := newPolicyDocumentService(manager, stores, false)
	require.NoError(t, err)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	require.NoError(t, kmsKeyProvisioner{kms: manager}.EnsureKey(ctx, "acme"))
	_, err = manager.RotateKey(ctx, xkmssign.DefaultKeyFor("acme"))
	require.NoError(t, err)
	sd, err := svc.Put(ctx, "acme", policy.Document{Kind: policy.KindSandbox, Name: tenantpolicy.DocumentName, Tenant: "acme", Version: 1,
		Spec: json.RawMessage(`{"policy":"required"}`)})
	require.NoError(t, err)
	require.Equal(t, xkmssign.VersionedKeyID(xkmssign.DefaultKeyFor("acme"), 2), sd.KeyID)

	provider, err := newTenantPolicyProvider(manager, stores)
	require.NoError(t, err)
	sp, err := provider.LookupSandboxPolicy(ctx, "acme")
	require.NoError(t, err, "the rotated generation's signature verifies")
	require.NotNil(t, sp)
}

// On a cluster node, the guard reads the backend the KMS routes the key to,
// and the one it would generate the key on: either one keeping keys on the
// node alone refuses, as does a backend that cannot be resolved, and no key is
// read or made. A cluster-shared backend for both passes.
func TestKmsKeyProvisioner_ClusterGuardReadsTheRoutedBackend(t *testing.T) {
	errRoute := errors.New("test: no backend available")
	for _, tc := range []struct {
		name     string
		kms      *fakePolicyKMS
		want     error
		wantGens int
	}{
		{"key routed to software", &fakePolicyKMS{keyBackend: config.BackendTypeSoftware, genBackend: "pkcs11"}, documents.ErrUnavailable, 0},
		{"generation routed to tpm2", &fakePolicyKMS{keyBackend: "vault", genBackend: "tpm2"}, documents.ErrUnavailable, 0},
		{"key backend unresolved", &fakePolicyKMS{keyBackendErr: errRoute, genBackend: "vault"}, documents.ErrUnavailable, 0},
		{"generation backend unresolved", &fakePolicyKMS{keyBackend: "vault", genBackendErr: errRoute}, documents.ErrUnavailable, 0},
		{"shared backends", &fakePolicyKMS{keyBackend: "vault", genBackend: "vault"}, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := kmsKeyProvisioner{kms: tc.kms, cluster: true}.EnsureKey(context.Background(), "acme")
			if tc.want == nil {
				require.NoError(t, err)
				require.Len(t, tc.kms.gets, 1)
				return
			}
			require.ErrorIs(t, err, tc.want)
			if tc.kms.keyBackendErr != nil || tc.kms.genBackendErr != nil {
				require.ErrorIs(t, err, errRoute, "the refusal keeps the routing failure as its cause")
			}
			require.Empty(t, tc.kms.gets, "the KMS is not asked for the key")
			require.Empty(t, tc.kms.gens, "no node-local key is generated")
		})
	}
	// Outside a cluster the backend is not consulted.
	fake := &fakePolicyKMS{keyBackend: config.BackendTypeSoftware, genBackend: config.BackendTypeSoftware}
	require.NoError(t, kmsKeyProvisioner{kms: fake}.EnsureKey(context.Background(), "acme"))
}

// The cluster signing guard reads the backend the KMS actually routes the
// policy key to (here software), not the configured kms.backend field.
func TestPolicyDocuments_ClusterGuardReadsRoutedKMSBackend(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Mode = config.ServerModeCluster
	cfg.KMS.Backend = config.BackendType("vault")
	cfg.Crypto.Subsystems.KMS.Backend = config.BackendType("pkcs11")
	s := &Server{config: cfg, kmsManager: policyDocsKMSForTest(t)}
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := s.policyDocuments().Put(ctx, "acme", policy.Document{Kind: policy.KindIntake, Name: "default", Tenant: "acme", Version: 1, Spec: json.RawMessage(`{"intake":"open"}`)})
	require.ErrorIs(t, err, documents.ErrUnavailable)
	_, err = s.kmsManager.GetKey(ctx, xkmssign.DefaultKeyFor("acme"))
	require.Error(t, err, "no node-local policy signing key is made")
}

func TestKMSBackendNodeLocal(t *testing.T) {
	for _, b := range []string{"", "software", "tpm2", "quantum"} {
		require.True(t, kmsBackendNodeLocal(config.BackendType(b)), b)
	}
	for _, b := range []string{"pkcs11", "awskms", "vault", "gcpkms", "azurekv"} {
		require.False(t, kmsBackendNodeLocal(config.BackendType(b)), b)
	}
}

// fakePolicyKMS scripts GetKey and GenerateKey answers.
type fakePolicyKMS struct {
	getErrs       []error
	genErr        error
	gets          []string
	gens          []string
	keyBackend    config.BackendType
	keyBackendErr error
	genBackend    config.BackendType
	genBackendErr error
}

func (f *fakePolicyKMS) KeyBackendType(context.Context, string) (config.BackendType, error) {
	return f.keyBackend, f.keyBackendErr
}

func (f *fakePolicyKMS) GenerateBackendType(context.Context, *xkmssdk.KeyAttributes) (config.BackendType, error) {
	return f.genBackend, f.genBackendErr
}

func (f *fakePolicyKMS) GetKey(_ context.Context, keyID string) (interface{}, error) {
	f.gets = append(f.gets, keyID)
	if len(f.getErrs) == 0 {
		return struct{}{}, nil
	}
	err := f.getErrs[0]
	f.getErrs = f.getErrs[1:]
	return nil, err
}

func (f *fakePolicyKMS) GenerateKey(_ context.Context, attrs *xkmssdk.KeyAttributes) (interface{}, error) {
	f.gens = append(f.gens, attrs.CN)
	return nil, f.genErr
}

func TestKmsKeyProvisioner_Paths(t *testing.T) {
	errMiss := &qberrors.QBError{Code: qberrors.ErrNotFound, Op: "test", Err: kms.ErrKeyNotFound}
	errGen := errors.New("test: generate failed")
	errGet := errors.New("test: kms unreachable")
	cases := []struct {
		name     string
		kms      *fakePolicyKMS
		want     error
		wantGens int
	}{
		{"existing key", &fakePolicyKMS{}, nil, 0},
		{"absent key generated", &fakePolicyKMS{getErrs: []error{errMiss}}, nil, 1},
		{"concurrent creator won", &fakePolicyKMS{getErrs: []error{errMiss}, genErr: errGen}, nil, 1},
		{"generate fails", &fakePolicyKMS{getErrs: []error{errMiss, errMiss}, genErr: errGen}, errGen, 1},
		{"lookup fails otherwise", &fakePolicyKMS{getErrs: []error{errGet}}, errGet, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := kmsKeyProvisioner{kms: tc.kms}.EnsureKey(context.Background(), "acme")
			assert.ErrorIs(t, err, tc.want)
			if tc.want == nil {
				assert.NoError(t, err)
			}
			assert.Len(t, tc.kms.gens, tc.wantGens)
			for _, id := range append(tc.kms.gets, tc.kms.gens...) {
				assert.Equal(t, "tenant/acme/policy-signing-acme", id, "the key id comes from the tenant argument only")
			}
		})
	}
}

func TestKmsKeyProvisioner_RefusesNoTenantAndNoKMS(t *testing.T) {
	assert.ErrorIs(t, kmsKeyProvisioner{kms: &fakePolicyKMS{}}.EnsureKey(context.Background(), ""), policy.ErrTenantRequired)
	assert.ErrorIs(t, kmsKeyProvisioner{}.EnsureKey(context.Background(), "acme"), documents.ErrUnavailable)
}

func TestPolicyDocuments_NilKMSManagerUnavailable(t *testing.T) {
	s := &Server{}
	svc := s.policyDocuments()
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := svc.Put(ctx, "acme", policy.Document{Kind: policy.KindIntake, Name: "default", Version: 1, Spec: json.RawMessage(`{"intake":"open"}`)})
	assert.ErrorIs(t, err, documents.ErrUnavailable)
	_, err = svc.Get(ctx, "acme", policy.KindIntake, "default")
	assert.ErrorIs(t, err, documents.ErrUnavailable)
	assert.Nil(t, s.policyDocs.Load(), "nothing is cached without a key manager")
}

func TestPolicyDocuments_ServiceIsMemoized(t *testing.T) {
	s := &Server{kmsManager: policyDocsKMSForTest(t)}
	first, err := s.policyDocumentService()
	require.NoError(t, err)
	second, err := s.policyDocumentService()
	require.NoError(t, err)
	assert.Same(t, first, second)
}

// TestPolicyDocuments_WorkloadNetworkRoundTrip pins that the documents
// service the server builds signs, stores, verifies and serves the
// workload-network kind (docs/SPEC.md service-policy row), and still refuses
// a spec outside its model.
func TestPolicyDocuments_WorkloadNetworkRoundTrip(t *testing.T) {
	svc, err := newPolicyDocumentService(policyDocsKMSForTest(t), oneStoreResolver{kv: qrdbsdk.NewMemoryKVStore()}, false)
	require.NoError(t, err)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	spec := `{"selector":{"matchLabels":{"app":"api"},"namespace":"default"},` +
		`"ingress":[{"peers":[{"selector":{"matchLabels":{"app":"web"}}}],"ports":[{"protocol":"TCP","port":8443}]}],` +
		`"egress":[{"peers":[{"identity":"spiffe://acme/svc/db.default"}],"ports":[{"port":5432}]}]}`
	sd, err := svc.Put(ctx, "acme", policy.Document{Kind: policy.KindWorkloadNetwork, Name: "api", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec)})
	require.NoError(t, err)
	assert.NotEmpty(t, sd.Signature)
	got, err := svc.Get(ctx, "acme", policy.KindWorkloadNetwork, "api")
	require.NoError(t, err)
	assert.JSONEq(t, spec, string(got.Spec))

	_, err = svc.Put(ctx, "acme", policy.Document{Kind: policy.KindWorkloadNetwork, Name: "bad", Tenant: "acme", Version: 1,
		Spec: json.RawMessage(`{"selector":{},"ingress":[{"peers":[]}]}`)})
	assert.ErrorIs(t, err, policy.ErrInvalidSpec)

	_, err = svc.Put(ctx, "acme", policy.Document{Kind: policy.KindWorkloadNetwork, Name: "foreign", Tenant: "acme", Version: 1,
		Spec: json.RawMessage(`{"selector":{},"egress":[{"peers":[{"identity":"spiffe://td.example/tenant/globex/svc/db.default"}]}]}`)})
	require.ErrorIs(t, err, policy.ErrInvalidSpec, "a peer identity of another tenant is refused")
	_, err = svc.Get(ctx, "acme", policy.KindWorkloadNetwork, "foreign")
	assert.Error(t, err, "the refused document is not stored")

	issued := `{"selector":{},"egress":[{"peers":[{"identity":"spiffe://td.example/tenant/acme/svc/db.default"}]}]}`
	_, err = svc.Put(ctx, "acme", policy.Document{Kind: policy.KindWorkloadNetwork, Name: "issued", Tenant: "acme", Version: 1, Spec: json.RawMessage(issued)})
	require.NoError(t, err, "a peer identity in the form the node issues is accepted")
	got, err = svc.Get(ctx, "acme", policy.KindWorkloadNetwork, "issued")
	require.NoError(t, err)
	assert.JSONEq(t, issued, string(got.Spec))
}

// policyDocumentsSetterFacade is a facade that accepts the documents service.
type policyDocumentsSetterFacade struct {
	service.QuicBaaS
	mounted documents.Servicer
}

func (f *policyDocumentsSetterFacade) SetPolicyDocumentService(svc documents.Servicer) {
	f.mounted = svc
}

// policyDocumentsPlainFacade is a facade without the setter.
type policyDocumentsPlainFacade struct {
	service.QuicBaaS
}

func TestPolicyDocuments_AttachSetsServiceOnFacade(t *testing.T) {
	s := &Server{}
	facade := &policyDocumentsSetterFacade{}
	s.attachPolicyDocumentService(facade)
	require.NotNil(t, facade.mounted, "the facade with the setter gets the service")
	assert.IsType(t, policyDocumentsProxy{}, facade.mounted)

	// A facade without the setter is left as is, without a panic.
	assert.NotPanics(t, func() { s.attachPolicyDocumentService(&policyDocumentsPlainFacade{}) })
}

// TestPolicyEvaluator_UnavailableServiceHasNoDocument proves the intake gate's
// evaluator reads a server without the document service as holding no
// document, so intake falls back to the Go default rather than refusing.
func TestPolicyEvaluator_UnavailableServiceRefuses(t *testing.T) {
	_, err := policyEvaluator{s: &Server{}}.Evaluate(context.Background(), "acme", policy.KindIntake, "proj-1", nil)
	if !errors.Is(err, documents.ErrUnavailable) {
		t.Fatalf("err = %v, want documents.ErrUnavailable", err)
	}
	if errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("err = %v wraps policy.ErrNotFound; an unavailable service must not read as no document", err)
	}
}

func TestPolicyEvaluator_UnavailableServiceRefusesIntake(t *testing.T) {
	gate := admission.Gate{Docs: policyEvaluator{s: &Server{}}}
	err := gate.AdmitIntake(context.Background(), "acme", "proj-1",
		&orchestration.Project{ID: "proj-1", TenantID: "acme"}, nil, &orchestration.Task{ID: "t1"})
	if err == nil {
		t.Fatal("AdmitIntake admitted while the policy document service is unavailable")
	}
	if !errors.Is(err, documents.ErrUnavailable) {
		t.Fatalf("err = %v, want documents.ErrUnavailable", err)
	}
}

// oneStoreResolver answers the same in-memory store for every tenant.
type oneStoreResolver struct{ kv qrdbsdk.KVStore }

func (r oneStoreResolver) Resolve(context.Context, string) (qrdbsdk.KVStore, error) {
	return r.kv, nil
}

// TestPolicyEvaluator_KMSDisabledAdmitsByGoDefault: on a node whose
// configuration disables KMS, a project whose store holds no document is
// decided by the Go default.
func TestPolicyEvaluator_KMSDisabledAdmitsByGoDefault(t *testing.T) {
	s := &Server{config: &config.Config{}}
	s.config.KMS.Enabled = false
	eval := policyEvaluator{s: s, stores: oneStoreResolver{kv: qrdbsdk.NewMemoryKVStore()}}
	_, err := eval.Evaluate(context.Background(), "acme", policy.KindIntake, "proj-1", nil)
	if !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("err = %v, want policy.ErrNotFound", err)
	}
	gate := admission.Gate{Docs: eval}
	project := &orchestration.Project{ID: "proj-1", TenantID: "acme"}
	task := &orchestration.Task{ID: "t1"}
	want := orchestration.AdmitIntake(project, nil, task)
	got := gate.AdmitIntake(context.Background(), "acme", "proj-1", project, nil, task)
	if !errors.Is(got, want) && (got != nil || want != nil) {
		t.Fatalf("AdmitIntake = %v, want the Go default %v", got, want)
	}
}

// TestPolicyEvaluator_KMSDisabledRefusesStoredDocument: a document stored by
// a peer, or before KMS was disabled, cannot be verified on this node, so
// intake for an open project is refused rather than admitted by default.
func TestPolicyEvaluator_KMSDisabledRefusesStoredDocument(t *testing.T) {
	s := &Server{config: &config.Config{}}
	s.config.KMS.Enabled = false
	kv := qrdbsdk.NewMemoryKVStore()
	require.NoError(t, kv.Put(context.Background(), "policy/intake/proj-1", []byte(`{"document":{}}`)))
	eval := policyEvaluator{s: s, stores: oneStoreResolver{kv: kv}}
	_, err := eval.Evaluate(context.Background(), "acme", policy.KindIntake, "proj-1", nil)
	if !errors.Is(err, documents.ErrUnavailable) || errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("err = %v, want documents.ErrUnavailable only", err)
	}
	gate := admission.Gate{Docs: eval}
	project := &orchestration.Project{ID: "proj-1", TenantID: "acme"}
	if err := gate.AdmitIntake(context.Background(), "acme", "proj-1", project, nil, &orchestration.Task{ID: "t1"}); err == nil {
		t.Fatal("AdmitIntake admitted an open project whose stored policy cannot be verified")
	}
}

// TestPolicyEvaluator_LegacyAdmissionDocumentRefusesWithoutKMS: a project's
// intake document stored under the admission kind it had before intake had
// its own is still read by the gate; on a node that cannot verify it, it
// refuses the work instead of reading as an absent policy.
func TestPolicyEvaluator_LegacyAdmissionDocumentRefusesWithoutKMS(t *testing.T) {
	s := &Server{config: &config.Config{}}
	s.config.KMS.Enabled = false
	kv := qrdbsdk.NewMemoryKVStore()
	eval := policyEvaluator{s: s, stores: oneStoreResolver{kv: kv}}
	gate := admission.Gate{Docs: eval}
	project := &orchestration.Project{ID: "proj-1", TenantID: "acme"}
	task := &orchestration.Task{ID: "t1"}
	if err := gate.AdmitIntake(context.Background(), "acme", "proj-1", project, nil, task); err != nil {
		t.Fatalf("AdmitIntake with no documents = %v, want admitted", err)
	}
	require.NoError(t, kv.Put(context.Background(), "policy/admission/proj-1", []byte(`{"document":{}}`)))
	err := gate.AdmitIntake(context.Background(), "acme", "proj-1", project, nil, task)
	if !errors.Is(err, documents.ErrUnavailable) {
		t.Fatalf("AdmitIntake with an unverifiable legacy admission document = %v, want documents.ErrUnavailable", err)
	}
}

// TestPolicyEvaluator_KMSDisabledWithoutStoreRefuses: absence cannot be
// confirmed without the tenant store, so intake refuses.
func TestPolicyEvaluator_KMSDisabledWithoutStoreRefuses(t *testing.T) {
	s := &Server{config: &config.Config{}}
	s.config.KMS.Enabled = false
	_, err := policyEvaluator{s: s}.Evaluate(context.Background(), "acme", policy.KindIntake, "proj-1", nil)
	if !errors.Is(err, documents.ErrUnavailable) || errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("err = %v, want documents.ErrUnavailable only", err)
	}
}

// TestPolicyEvaluator_KMSEnabledWithoutManagerRefuses: KMS is configured but
// the key manager is not up, so the document service is unavailable and
// intake refuses.
func TestPolicyEvaluator_KMSEnabledWithoutManagerRefuses(t *testing.T) {
	s := &Server{config: &config.Config{}}
	s.config.KMS.Enabled = true
	_, err := policyEvaluator{s: s}.Evaluate(context.Background(), "acme", policy.KindIntake, "proj-1", nil)
	if !errors.Is(err, documents.ErrUnavailable) || errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("err = %v, want documents.ErrUnavailable only", err)
	}
}
