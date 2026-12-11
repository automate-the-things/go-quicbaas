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

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/kinds"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// policyKeyManager is the part of the KMS service the key provisioner uses.
type policyKeyManager interface {
	GetKey(ctx context.Context, keyID string) (interface{}, error)
	GenerateKey(ctx context.Context, attrs *xkmssdk.KeyAttributes) (interface{}, error)
}

// kmsKeyProvisioner creates a tenant's policy signing key on first use.
type kmsKeyProvisioner struct {
	kms policyKeyManager
}

var _ documents.KeyProvisioner = kmsKeyProvisioner{}

// EnsureKey makes sure tenant's policy signing key exists. The key ID comes
// only from the authenticated tenant argument, and the request context is
// passed through as is: the key is created in the caller's own tenant.
func (p kmsKeyProvisioner) EnsureKey(ctx context.Context, tenant string) error {
	if p.kms == nil {
		return documents.ErrUnavailable
	}
	if tenant == "" {
		return policy.ErrTenantRequired
	}
	keyID := xkmssign.DefaultKeyFor(tenant)
	_, err := p.kms.GetKey(ctx, keyID)
	if err == nil {
		return nil
	}
	if !keyNotFound(err) {
		return fmt.Errorf("policy signing key %s: %w", keyID, err)
	}
	_, genErr := p.kms.GenerateKey(ctx, &xkmssdk.KeyAttributes{
		CN:            keyID,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.ECDSA,
		ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
	})
	if genErr == nil {
		return nil
	}
	// A concurrent creator may have won the race.
	if _, err := p.kms.GetKey(ctx, keyID); err == nil {
		return nil
	}
	return genErr
}

// keyNotFound reports whether a GetKey error means the key does not exist,
// as opposed to the KMS failing to answer.
func keyNotFound(err error) bool {
	return errors.Is(err, kms.ErrKeyNotFound) || qberrors.IsNotFound(err)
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
// unavailable no document can be read, so the evaluation fails with
// documents.ErrUnavailable and the caller refuses: only the store reports a
// real absence (policy.ErrNotFound).
type policyEvaluator struct{ s *Server }

func (p policyEvaluator) Evaluate(ctx context.Context, tenant string, kind policy.Kind, name string, input any) (policy.Decision, error) {
	svc, err := p.s.policyDocumentService()
	if err != nil {
		return policy.Decision{}, fmt.Errorf("policy %s/%s: %w", kind, name, err)
	}
	return svc.Evaluate(ctx, tenant, kind, name, input)
}

// policyDocuments is the signed policy documents service every transport
// serves.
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
	adapter, err := xkmssign.New(crypto.NewMemoryCryptoManager(s.kmsManager), nil)
	if err != nil {
		return nil, documents.ErrUnavailable
	}
	engine, err := kinds.New(adapter)
	if err != nil {
		return nil, documents.ErrUnavailable
	}
	store, err := policy.NewStore(s.liveTenantStoreResolver(), engine)
	if err != nil {
		return nil, documents.ErrUnavailable
	}
	svc, err := documents.New(store, adapter, kmsKeyProvisioner{kms: s.kmsManager})
	if err != nil {
		return nil, documents.ErrUnavailable
	}
	if !s.policyDocs.CompareAndSwap(nil, svc) {
		return s.policyDocs.Load(), nil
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
