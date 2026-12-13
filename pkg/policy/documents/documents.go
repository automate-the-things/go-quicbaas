// Package documents signs and stores tenant policy documents and reads them
// back verified. It is the service the REST, gRPC and MCP put and get verbs
// share.
package documents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

var (
	// ErrNoStore refuses a service without a policy store.
	ErrNoStore = errors.New("documents: no policy store")
	// ErrNoSigner refuses a service without a signer.
	ErrNoSigner = errors.New("documents: no signer")
	// ErrNoKeys refuses a service without a key provisioner.
	ErrNoKeys = errors.New("documents: no key provisioner")
	// ErrUnavailable reports that the documents service cannot be built on
	// this node (no key manager).
	ErrUnavailable = errors.New("documents: policy document service unavailable")
)

// KeyProvisioner makes sure the tenant's policy signing key exists before a
// document is signed with it.
type KeyProvisioner interface {
	EnsureKey(ctx context.Context, tenant string) error
}

// Servicer puts and gets a tenant's signed policy documents.
type Servicer interface {
	Put(ctx context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error)
	Get(ctx context.Context, tenant string, kind policy.Kind, name string) (policy.Document, error)
}

// Service signs documents with the tenant's key and keeps them in a policy
// store that re-verifies them on every read.
// A later slice folds this store with the tenant policy provider's store into one.
type Service struct {
	store  *policy.Store
	signer policy.Signer
	keys   KeyProvisioner
}

var _ Servicer = (*Service)(nil)

// New builds a Service. Every argument is required.
func New(store *policy.Store, signer policy.Signer, keys KeyProvisioner) (*Service, error) {
	if store == nil {
		return nil, ErrNoStore
	}
	if signer == nil {
		return nil, ErrNoSigner
	}
	if keys == nil {
		return nil, ErrNoKeys
	}
	return &Service{store: store, signer: signer, keys: keys}, nil
}

// Put signs doc with tenant's key and stores it. A document naming another
// tenant is refused: a caller writes only its own tenant's documents.
func (s *Service) Put(ctx context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	if tenant == "" {
		return policy.SignedDocument{}, policy.ErrTenantRequired
	}
	if doc.Tenant == "" {
		doc.Tenant = tenant
	}
	if doc.Tenant != tenant {
		return policy.SignedDocument{}, policy.ErrWrongTenant
	}
	if err := checkSpecObject(doc.Spec); err != nil {
		return policy.SignedDocument{}, err
	}
	if err := s.keys.EnsureKey(ctx, tenant); err != nil {
		return policy.SignedDocument{}, err
	}
	sd, err := policy.Sign(ctx, s.signer, doc)
	if err != nil {
		return policy.SignedDocument{}, err
	}
	if err := s.store.Put(ctx, tenant, sd); err != nil {
		return policy.SignedDocument{}, err
	}
	return sd, nil
}

// checkSpecObject refuses a spec whose top level is not a JSON object (null,
// an array, a scalar, or no spec at all), before any key is provisioned or
// anything is signed: a null spec would decode into a zero-valued policy
// that meters or restricts nothing.
func checkSpecObject(spec json.RawMessage) error {
	var obj map[string]json.RawMessage
	trimmed := bytes.TrimSpace(spec)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("%w: spec must be a JSON object", policy.ErrInvalidDoc)
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return fmt.Errorf("%w: spec must be a JSON object: %w", policy.ErrInvalidDoc, err)
	}
	return nil
}

// Get reads tenant's document kind/name, verified by the store.
func (s *Service) Get(ctx context.Context, tenant string, kind policy.Kind, name string) (policy.Document, error) {
	if tenant == "" {
		return policy.Document{}, policy.ErrTenantRequired
	}
	l, err := s.store.Get(ctx, tenant, kind, name)
	if err != nil {
		return policy.Document{}, err
	}
	return l.Document(), nil
}

// Evaluate decides input against tenant's document kind/name: the document
// is read from the store, verified, and run by the engine's evaluator for its
// kind. An absent document is policy.ErrNotFound.
func (s *Service) Evaluate(ctx context.Context, tenant string, kind policy.Kind, name string, input any) (policy.Decision, error) {
	return s.store.Evaluate(ctx, tenant, kind, name, input)
}
