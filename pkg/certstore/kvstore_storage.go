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

package certstore

import (
	"context"
	"crypto/x509"
	"errors"
	"slices"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// Compile-time interface compliance check.
var _ xkmssdk.CertificateStorageAdapter = (*KVStoreCertStorage)(nil)

// kvStoreTimeout is the default timeout for KVStore operations.
// QuicRaft's SyncRead requires a context with a deadline.
const kvStoreTimeout = 30 * time.Second

// certEntityType and chainEntityType are the DAO entity types of the stored
// certificates and chains. The DAO owns the key layout under them.
const (
	certEntityType  = "certstore_certificate"
	chainEntityType = "certstore_chain"
)

// certRecord is the tagged entity a certificate is stored as.
type certRecord struct {
	ID     uint64 `json:"id"`
	CertID string `json:"cert_id"`
	DER    []byte `json:"der"`
}

// EntityID implements the DAO entity contract.
func (r *certRecord) EntityID() uint64 { return r.ID }

// SetEntityID implements the DAO entity contract.
func (r *certRecord) SetEntityID(id uint64) { r.ID = id }

// RecordName implements kvstore.NamedEntity.
func (r *certRecord) RecordName() string { return r.CertID }

// chainRecord is the tagged entity a certificate chain is stored as, one DER
// blob per certificate in chain order.
type chainRecord struct {
	ID     uint64   `json:"id"`
	CertID string   `json:"cert_id"`
	DERs   [][]byte `json:"ders"`
}

// EntityID implements the DAO entity contract.
func (r *chainRecord) EntityID() uint64 { return r.ID }

// SetEntityID implements the DAO entity contract.
func (r *chainRecord) SetEntityID(id uint64) { r.ID = id }

// RecordName implements kvstore.NamedEntity.
func (r *chainRecord) RecordName() string { return r.CertID }

// KVStoreCertStorage is go-xkms's certificate storage over go-qrdb entities.
// A certificate and a chain may share an ID: they are separate entity types.
type KVStoreCertStorage struct {
	certs  *kvstore.NamedDAO[*certRecord]
	chains *kvstore.NamedDAO[*chainRecord]
}

// NewKVStoreCertStorage opens the certificates and chains kept in store.
// Returns ErrNilKVStore if store is nil.
func NewKVStoreCertStorage(store qrdbsdk.KVStore) (*KVStoreCertStorage, error) {
	if store == nil {
		return nil, ErrNilKVStore
	}
	certs, err := kvstore.NewNamedDAO(store, certEntityType, func() *certRecord { return &certRecord{} })
	if err != nil {
		return nil, errors.Join(ErrStorageOpen, err)
	}
	chains, err := kvstore.NewNamedDAO(store, chainEntityType, func() *chainRecord { return &chainRecord{} })
	if err != nil {
		return nil, errors.Join(ErrStorageOpen, err)
	}
	return &KVStoreCertStorage{certs: certs, chains: chains}, nil
}

// SaveCert stores a certificate under id, replacing the one it holds.
func (s *KVStoreCertStorage) SaveCert(ctx context.Context, id string, cert *x509.Certificate) error {
	if id == "" {
		return ErrEmptyCertID
	}
	if cert == nil {
		return ErrNilCertificate
	}
	kvCtx, cancel := context.WithTimeout(ctx, kvStoreTimeout)
	defer cancel()
	if err := s.certs.Put(kvCtx, &certRecord{CertID: id, DER: cert.Raw}); err != nil {
		return errors.Join(ErrStoragePut, err)
	}
	return nil
}

// GetCert retrieves a certificate by ID and parses it from DER encoding.
func (s *KVStoreCertStorage) GetCert(ctx context.Context, id string) (*x509.Certificate, error) {
	if id == "" {
		return nil, ErrEmptyCertID
	}
	kvCtx, cancel := context.WithTimeout(ctx, kvStoreTimeout)
	defer cancel()
	record, found, err := s.certs.Get(kvCtx, id)
	if err != nil {
		return nil, errors.Join(ErrStorageGet, err)
	}
	if !found {
		return nil, ErrCertNotFound
	}
	cert, err := x509.ParseCertificate(record.DER)
	if err != nil {
		return nil, errors.Join(ErrCertCorrupted, err)
	}
	return cert, nil
}

// DeleteCert removes a certificate by ID from storage.
func (s *KVStoreCertStorage) DeleteCert(ctx context.Context, id string) error {
	if id == "" {
		return ErrEmptyCertID
	}
	kvCtx, cancel := context.WithTimeout(ctx, kvStoreTimeout)
	defer cancel()
	if err := s.certs.Delete(kvCtx, id); err != nil {
		return errors.Join(ErrStorageDelete, err)
	}
	return nil
}

// SaveCertChain stores a certificate chain under id, replacing the one it holds.
func (s *KVStoreCertStorage) SaveCertChain(ctx context.Context, id string, chain []*x509.Certificate) error {
	if id == "" {
		return ErrEmptyCertID
	}
	if len(chain) == 0 {
		return ErrEmptyCertChain
	}
	ders := make([][]byte, len(chain))
	for i, cert := range chain {
		if cert == nil {
			return &NilCertInChainError{Index: i}
		}
		ders[i] = cert.Raw
	}
	kvCtx, cancel := context.WithTimeout(ctx, kvStoreTimeout)
	defer cancel()
	if err := s.chains.Put(kvCtx, &chainRecord{CertID: id, DERs: ders}); err != nil {
		return errors.Join(ErrStoragePut, err)
	}
	return nil
}

// GetCertChain retrieves and decodes a certificate chain by ID.
func (s *KVStoreCertStorage) GetCertChain(ctx context.Context, id string) ([]*x509.Certificate, error) {
	if id == "" {
		return nil, ErrEmptyCertID
	}
	kvCtx, cancel := context.WithTimeout(ctx, kvStoreTimeout)
	defer cancel()
	record, found, err := s.chains.Get(kvCtx, id)
	if err != nil {
		return nil, errors.Join(ErrStorageGet, err)
	}
	if !found {
		return nil, ErrCertChainNotFound
	}
	if len(record.DERs) == 0 {
		return nil, ErrChainCorrupted
	}
	chain := make([]*x509.Certificate, len(record.DERs))
	for i, der := range record.DERs {
		if chain[i], err = x509.ParseCertificate(der); err != nil {
			return nil, errors.Join(ErrChainCorrupted, err)
		}
	}
	return chain, nil
}

// ListCerts returns the IDs of all stored individual certificates in ascending
// order; chains are not among them. A record it cannot read is an error, never
// a shorter list.
func (s *KVStoreCertStorage) ListCerts(ctx context.Context) ([]string, error) {
	kvCtx, cancel := context.WithTimeout(ctx, kvStoreTimeout)
	defer cancel()
	records, err := s.certs.List(kvCtx)
	if err != nil {
		return nil, errors.Join(ErrStorageList, err)
	}
	ids := make([]string, len(records))
	for i, record := range records {
		ids[i] = record.CertID
	}
	slices.Sort(ids)
	return ids, nil
}

// CertExists checks whether a certificate with the given ID exists.
func (s *KVStoreCertStorage) CertExists(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, ErrEmptyCertID
	}
	kvCtx, cancel := context.WithTimeout(ctx, kvStoreTimeout)
	defer cancel()
	_, found, err := s.certs.Get(kvCtx, id)
	if err != nil {
		return false, errors.Join(ErrStorageGet, err)
	}
	return found, nil
}

// Close is a no-op because the KVStore lifecycle is managed by QuicBaaS.
func (s *KVStoreCertStorage) Close() error {
	return nil
}

// NilCertInChainError provides the index of the nil certificate in the chain.
type NilCertInChainError struct {
	Index int
}

// Error implements the error interface.
func (e *NilCertInChainError) Error() string {
	return ErrNilCertInChain.Error()
}

// Is allows errors.Is to match against ErrNilCertInChain.
func (e *NilCertInChainError) Is(target error) bool {
	return target == ErrNilCertInChain
}
