// Package documents signs and stores tenant policy documents and reads them
// back verified. It is the service the REST, gRPC and MCP put and get verbs
// share.
package documents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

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
// tenant is refused: a caller writes only its own tenant's documents. A kind
// that a component owns is refused (policy.ErrOwnedKind), and so is, outside
// the system tenant, a kind only that tenant holds (policy.ErrSystemKind).
func (s *Service) Put(ctx context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	return s.put(ctx, "", tenant, doc)
}

// PutOwned is Put for the component that owns doc's kind, which names itself
// as owner. Any other owner, an empty one and a kind nobody owns are
// policy.ErrOwnedKind; a system kind is refused outside the system tenant as
// in Put.
//
// The owner is the calling component's own word and proves nothing about a
// remote caller, so no transport may reach PutOwned: it is not in Servicer,
// and must not be added to it.
func (s *Service) PutOwned(ctx context.Context, owner, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	if owner == "" {
		return policy.SignedDocument{}, fmt.Errorf("%w: %s/%s", policy.ErrOwnedKind, doc.Kind, doc.Name)
	}
	return s.put(ctx, owner, tenant, doc)
}

// put checks doc and its kind's rules, then signs and stores it. The writer
// is the component that writes, empty for the document verbs. Every refusal
// comes before the key is made or anything is signed.
func (s *Service) put(ctx context.Context, writer, tenant string, doc policy.Document) (policy.SignedDocument, error) {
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
	if err := s.checkWriter(writer, doc); err != nil {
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

// checkWriter holds writer and the document's tenant to the rules the kind's
// evaluator states.
func (s *Service) checkWriter(writer string, doc policy.Document) error {
	rules, err := s.store.Rules(doc.Kind)
	if err != nil {
		// A document without a kind or with an invalid name is reported as
		// an invalid document, before its kind is said to be unknown.
		if _, perr := doc.Payload(); perr != nil {
			return perr
		}
		return err
	}
	if rules.Owner != writer {
		return fmt.Errorf("%w: %s/%s", policy.ErrOwnedKind, doc.Kind, doc.Name)
	}
	if rules.SystemOnly && !qrdbsdk.IsSystemTenant(doc.Tenant) {
		return fmt.Errorf("%w: %s/%s", policy.ErrSystemKind, doc.Kind, doc.Name)
	}
	return nil
}

// checkSpecObject refuses a spec whose top level is not a JSON object (null,
// an array, a scalar, or no spec at all), before any key is provisioned or
// anything is signed: a null spec would decode into a zero-valued policy
// that meters or restricts nothing.
func checkSpecObject(spec json.RawMessage) error {
	return policy.CheckSpecObject(spec)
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
