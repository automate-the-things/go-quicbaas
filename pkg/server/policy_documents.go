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
	"crypto/elliptic"
	"crypto/x509"
	"errors"
	"fmt"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/agentkinds"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// policyKeyManager is the part of the KMS service the key provisioner uses.
type policyKeyManager interface {
	GetKey(ctx context.Context, keyID string) (interface{}, error)
	GenerateKey(ctx context.Context, attrs *xkmssdk.KeyAttributes) (interface{}, error)
	KeyBackendType(ctx context.Context, keyID string) (config.BackendType, error)
	GenerateBackendType(ctx context.Context, attrs *xkmssdk.KeyAttributes) (config.BackendType, error)
}

// kmsKeyProvisioner creates a tenant's policy signing key on first use.
type kmsKeyProvisioner struct {
	kms policyKeyManager
	// cluster is set on a cluster node. The documents are replicated, so a
	// key on a backend that keeps its material on the node alone
	// (kmsBackendNodeLocal) could not verify them on a peer, and a put on the
	// peer would make different material under the same ID: EnsureKey refuses
	// when the backend that handles the key, or would generate it, is one.
	cluster bool
}

// kmsBackendNodeLocal reports whether a KMS backend keeps its key material on
// the node alone, as the KMS key owner stores treat it (kmsKeyOwnerStores);
// the empty backend is the software default.
func kmsBackendNodeLocal(backend config.BackendType) bool {
	switch string(backend) {
	case "", "software", "tpm2", "quantum":
		return true
	}
	return false
}

var _ documents.KeyProvisioner = kmsKeyProvisioner{}

// EnsureKey makes sure tenant's policy signing key exists. The key ID comes
// only from the authenticated tenant argument, and the request context is
// passed through as is: the key is created in the caller's own tenant. A key
// is generated only when the KMS reports it absent; any other lookup error is
// returned.
func (p kmsKeyProvisioner) EnsureKey(ctx context.Context, tenant string) error {
	if p.kms == nil {
		return documents.ErrUnavailable
	}
	if tenant == "" {
		return policy.ErrTenantRequired
	}
	keyID := xkmssign.DefaultKeyFor(tenant)
	attrs := &xkmssdk.KeyAttributes{
		CN:            keyID,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.ECDSA,
		ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
	}
	if p.cluster {
		if err := p.refuseNodeLocal(ctx, keyID, attrs); err != nil {
			return err
		}
	}
	if _, err := p.kms.GetKey(ctx, keyID); err == nil {
		return nil
	} else if !qberrors.IsNotFound(err) && !errors.Is(err, kms.ErrKeyNotFound) {
		return fmt.Errorf("policy signing key %s: %w", keyID, err)
	}
	_, genErr := p.kms.GenerateKey(ctx, attrs)
	if genErr == nil {
		return nil
	}
	// A concurrent creator may have won the race.
	if _, err := p.kms.GetKey(ctx, keyID); err == nil {
		return nil
	}
	return genErr
}

// refuseNodeLocal refuses a cluster's policy signing key when the KMS backend
// that signs and verifies with it, or the one that would generate it, keeps
// its material on the node alone. A backend that cannot be resolved refuses
// too.
func (p kmsKeyProvisioner) refuseNodeLocal(ctx context.Context, keyID string, attrs *xkmssdk.KeyAttributes) error {
	handling, err := p.kms.KeyBackendType(ctx, keyID)
	if err != nil {
		return fmt.Errorf("%w: resolve the KMS backend of policy signing key %s: %w", documents.ErrUnavailable, keyID, err)
	}
	generating, err := p.kms.GenerateBackendType(ctx, attrs)
	if err != nil {
		return fmt.Errorf("%w: resolve the KMS backend that would generate policy signing key %s: %w", documents.ErrUnavailable, keyID, err)
	}
	for _, backend := range []config.BackendType{handling, generating} {
		if kmsBackendNodeLocal(backend) {
			return fmt.Errorf("%w: this cluster's KMS backend %q keeps keys on each node, so policy signing key %s could not verify the replicated documents on a peer; select a cluster-shared KMS backend for policy documents", documents.ErrUnavailable, backend, keyID)
		}
	}
	return nil
}

// versionedKMS is the part of the KMS service that signs and verifies with a
// specific key generation.
type versionedKMS interface {
	CurrentKeyVersion(ctx context.Context, keyID string) (int, error)
	SignVersion(ctx context.Context, keyID string, version int, digest []byte, algorithm string) ([]byte, error)
	VerifyVersion(ctx context.Context, keyID string, version int, digest, signature []byte, algorithm string) (bool, error)
}

// policyKeyOps is xkmssign.VersionedKeyOps over the KMS service: a policy
// document is signed with its key's current generation, which a rotation
// advances, and verified with the generation its envelope records.
type policyKeyOps struct {
	*crypto.MemoryCryptoManager
	kms versionedKMS
}

var _ xkmssign.VersionedKeyOps = policyKeyOps{}

func (o policyKeyOps) CurrentKeyVersion(ctx context.Context, keyID string) (int, error) {
	return o.kms.CurrentKeyVersion(ctx, keyID)
}

func (o policyKeyOps) SignVersion(ctx context.Context, keyID string, version int, input []byte, hashAlgorithm string) ([]byte, error) {
	digest, err := o.Hash(ctx, input, hashAlgorithm)
	if err != nil {
		return nil, err
	}
	return o.kms.SignVersion(ctx, keyID, version, digest, hashAlgorithm)
}

func (o policyKeyOps) VerifyVersion(ctx context.Context, keyID string, version int, input, signature []byte, hashAlgorithm string) (bool, error) {
	digest, err := o.Hash(ctx, input, hashAlgorithm)
	if err != nil {
		return false, err
	}
	return o.kms.VerifyVersion(ctx, keyID, version, digest, signature, hashAlgorithm)
}

// policyDocumentsProxy resolves the documents service on every call, so the
// transports can be wired before the key manager exists.
type policyDocumentsProxy struct {
	s *Server
}

var _ documents.Servicer = policyDocumentsProxy{}

func (p policyDocumentsProxy) Put(ctx context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	svc, err := p.s.policyDocumentService()
	if err != nil {
		return policy.SignedDocument{}, err
	}
	return svc.Put(ctx, tenant, doc)
}

func (p policyDocumentsProxy) Get(ctx context.Context, tenant string, kind policy.Kind, name string) (policy.Document, error) {
	svc, err := p.s.policyDocumentService()
	if err != nil {
		return policy.Document{}, err
	}
	return svc.Get(ctx, tenant, kind, name)
}

// policyEvaluator decides inputs against a tenant's signed policy documents
// through the document service, built on first use. While the service is
// unavailable, Evaluate answers an error wrapping documents.ErrUnavailable, so
// the intake gate refuses rather than admitting by the Go default. A node
// whose configuration disables KMS cannot verify a document, but one may
// still be stored (written by a peer or before a configuration change): the
// store is read, and only a confirmed absence is policy.ErrNotFound; a
// present document refuses with documents.ErrUnavailable.
type policyEvaluator struct {
	s *Server
	// stores overrides the server's tenant store resolver (tests).
	stores qrdbsdk.TenantStoreResolver
}

func (p policyEvaluator) Evaluate(ctx context.Context, tenant string, kind policy.Kind, name string, input any) (policy.Decision, error) {
	if p.s.config != nil && !p.s.config.KMS.Enabled {
		stores := p.stores
		if stores == nil {
			stores = p.s.liveTenantStoreResolver()
		}
		present, err := policy.Present(ctx, stores, tenant, kind, name)
		if err != nil {
			return policy.Decision{}, fmt.Errorf("%w: policy document %s/%s: %w", documents.ErrUnavailable, kind, name, err)
		}
		if !present {
			return policy.Decision{}, fmt.Errorf("%w: %s/%s", policy.ErrNotFound, kind, name)
		}
		return policy.Decision{}, fmt.Errorf("%w: a signed policy document %s/%s is stored, but KMS is disabled on this node, so it cannot be verified", documents.ErrUnavailable, kind, name)
	}
	svc, err := p.s.policyDocumentService()
	if err != nil {
		return policy.Decision{}, fmt.Errorf("policy documents for %s/%s: %w", kind, name, err)
	}
	return svc.Evaluate(ctx, tenant, kind, name, input)
}

// Present reports whether tenant's store holds a document of kind and name,
// without verifying it (the intake gate's check for a retired kind).
func (p policyEvaluator) Present(ctx context.Context, tenant string, kind policy.Kind, name string) (bool, error) {
	stores := p.stores
	if stores == nil {
		stores = p.s.liveTenantStoreResolver()
	}
	return policy.Present(ctx, stores, tenant, kind, name)
}

func (s *Server) policyDocuments() documents.Servicer {
	return policyDocumentsProxy{s: s}
}

// policyDocumentService returns the memoized documents service, building it
// on first use. Without a key manager it answers documents.ErrUnavailable and
// caches nothing.
func (s *Server) policyDocumentService() (*documents.Service, error) {
	if svc := s.policyDocs.Load(); svc != nil {
		return svc, nil
	}
	if s.kmsManager == nil {
		return nil, documents.ErrUnavailable
	}
	svc, err := newPolicyDocumentService(s.kmsManager, s.liveTenantStoreResolver(), s.config != nil && s.isClusterMode())
	if err != nil {
		return nil, err
	}
	if !s.policyDocs.CompareAndSwap(nil, svc) {
		return s.policyDocs.Load(), nil
	}
	return svc, nil
}

// newPolicyDocumentService builds the documents service over the KMS manager
// and the tenant stores: the engine holds the core kinds and the agent base's.
func newPolicyDocumentService(km *kms.KMSService, stores qrdbsdk.TenantStoreResolver, cluster bool) (*documents.Service, error) {
	adapter, err := xkmssign.New(policyKeyOps{MemoryCryptoManager: crypto.NewMemoryCryptoManager(km), kms: km}, nil)
	if err != nil {
		return nil, documents.ErrUnavailable
	}
	engine, err := agentkinds.NewEngine(adapter)
	if err != nil {
		return nil, documents.ErrUnavailable
	}
	store, err := policy.NewStore(stores, engine)
	if err != nil {
		return nil, documents.ErrUnavailable
	}
	svc, err := documents.New(store, adapter, kmsKeyProvisioner{kms: km, cluster: cluster})
	if err != nil {
		return nil, documents.ErrUnavailable
	}
	return svc, nil
}

// policyDocumentServiceSetter is the optional facade interface that mounts the
// documents service for the embedded SDK transport.
type policyDocumentServiceSetter interface {
	SetPolicyDocumentService(documents.Servicer)
}

// attachPolicyDocumentService mounts the policy documents service on a facade
// that accepts it; a facade without the setter is left as is.
func (s *Server) attachPolicyDocumentService(svc service.QuicBaaS) {
	if setter, ok := svc.(policyDocumentServiceSetter); ok {
		setter.SetPolicyDocumentService(s.policyDocuments())
	}
}
