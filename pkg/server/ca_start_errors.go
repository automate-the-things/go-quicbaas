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
	"crypto"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
)

// ErrCAStoreUnloadable is returned when start-up finds a CA store that holds a
// certificate authority, or part of one, that it could not load. Start-up
// refuses rather than creating a new CA; match it with errors.Is. The load
// failure is wrapped as the cause.
var ErrCAStoreUnloadable = errors.New("the CA store holds a certificate authority that could not be loaded; start refused")

// errCAHierarchyNotStaged is the cause start-up gives, under
// ErrCAStoreUnloadable, when the cluster CA's stores hold none of it. The cluster CA is created only by the first node's pre-stage of its
// whole hierarchy (root and cluster intermediate); start-up never creates it,
// because the runtime CA would write the root alone.
var errCAHierarchyNotStaged = errors.New("the cluster CA hierarchy is not staged in its stores; start refused")

// caStore is where a CA keeps what start-up looks for before it adopts or
// creates a CA: a certificate and a key for each identity the CA
// configuration names, and any CA certificate or CA key kept under a name the
// configuration no longer gives.
//
// keys resolves the key backend for a store type. When it is nil no key is
// looked for.
type caStore struct {
	identities []xkmssdk.TrustedCAIdentity
	certs      xkmssdk.CertStore
	keys       xkmssdk.TrustedCABackendForStoreFunc
	// certIDs lists the ids of every certificate the certificate store
	// holds, whatever its name, so a CA kept under a name the configuration
	// no longer gives is found. When it is nil no other name is looked for.
	certIDs func(context.Context) ([]string, error)
	// staged is set when the CA is created only by staging its whole
	// hierarchy elsewhere (the cluster CA): a store that holds none of it is
	// refused, under ErrCAStoreUnloadable, instead of initialized.
	staged bool
	// localKeys is the node-local CA keystore start-up opened (the PKCS#8
	// store under the data directory), scanned for CA keys whatever backend
	// the configured identities name now: a CA key left there by a previous
	// signing backend (software before a switch to hardware) still occupies
	// the store. Nil when there is none to scan.
	localKeys xkmssdk.ServiceBackend
}

// caStoreItem is one thing of a CA that start-up looks for: the certificate
// or the key of a named identity.
type caStoreItem struct {
	kind     string
	identity string
}

func (i caStoreItem) String() string {
	return fmt.Sprintf("%s of %q", i.kind, i.identity)
}

// caStoreLookup is what start-up found of the configured identities.
type caStoreLookup struct {
	found, missing []caStoreItem
	// certs holds the certificate of each configured identity found, by name.
	certs map[string]*x509.Certificate
	// publics holds the public key of the backend signer of each configured
	// identity whose key was found, by name.
	publics map[string]crypto.PublicKey
}

// configured looks up the certificate and the key of each identity the CA
// configuration names. A lookup that fails other than with not-found returns
// an error: start-up cannot tell what the store holds.
func (st caStore) configured(ctx context.Context) (caStoreLookup, error) {
	look := caStoreLookup{
		certs:   make(map[string]*x509.Certificate, len(st.identities)),
		publics: make(map[string]crypto.PublicKey, len(st.identities)),
	}
	record := func(item caStoreItem, lookupErr error, notFound bool) error {
		switch {
		case lookupErr == nil:
			look.found = append(look.found, item)
		case notFound:
			look.missing = append(look.missing, item)
		default:
			return fmt.Errorf("look up the %s: %w", item, lookupErr)
		}
		return nil
	}
	for i := range st.identities {
		id := &st.identities[i]
		cn := id.Subject.CommonName
		cert, certErr := st.certs.GetCertificate(cn)
		if recErr := record(caStoreItem{kind: "certificate", identity: cn}, certErr, isCertNotFound(certErr)); recErr != nil {
			return caStoreLookup{}, recErr
		}
		if certErr == nil {
			look.certs[cn] = cert
		}
		if st.keys == nil {
			continue
		}
		item := caStoreItem{kind: "key", identity: cn}
		attrs, backend, err := st.keyBackend(ctx, id)
		if err != nil {
			return caStoreLookup{}, fmt.Errorf("look up the %s: %w", item, err)
		}
		_, keyErr := backend.GetKey(ctx, attrs)
		if recErr := record(item, keyErr, errors.Is(keyErr, xkmssdk.ErrBackendKeyNotFound)); recErr != nil {
			return caStoreLookup{}, recErr
		}
		if keyErr != nil {
			continue
		}
		signer, err := backend.Signer(ctx, attrs)
		if err != nil {
			return caStoreLookup{}, fmt.Errorf("open the signer of the %s: %w", item, err)
		}
		look.publics[cn] = signer.Public()
	}
	return look, nil
}

// keyBackend returns the key attributes of an identity and the backend its
// key is kept in.
func (st caStore) keyBackend(ctx context.Context, id *xkmssdk.TrustedCAIdentity) (*xkmssdk.KeyAttributes, xkmssdk.ServiceBackend, error) {
	attrs, err := id.ToKeyAttributes(ctx)
	if err != nil {
		return nil, nil, err
	}
	backend, err := st.keys(id.Subject.CommonName, attrs.StoreType)
	if err != nil {
		return nil, nil, err
	}
	return attrs, backend, nil
}

// verifyHierarchy checks that the certificate of each configured identity is
// a CA certificate signed by its parent: the identity its ParentCA names, the
// identity before it when ParentCA is empty, or itself for a root. A
// certificate under the expected name that is a leaf, or belongs to another
// hierarchy, cannot issue a valid chain, so the CA is not adopted.
func (st caStore) verifyHierarchy(certs map[string]*x509.Certificate) error {
	for i := range st.identities {
		id := &st.identities[i]
		cn := id.Subject.CommonName
		cert := certs[cn]
		if cert == nil {
			return fmt.Errorf("the certificate of %q is not in the store", cn)
		}
		if !cert.BasicConstraintsValid || !cert.IsCA {
			return fmt.Errorf("the certificate of %q is not a CA certificate", cn)
		}
		parentCN := cn
		if !id.IsRoot {
			parentCN = id.ParentCA
			if parentCN == "" {
				if i == 0 {
					return fmt.Errorf("the CA configuration names no parent for %q", cn)
				}
				parentCN = st.identities[i-1].Subject.CommonName
			}
		}
		parent := certs[parentCN]
		if parent == nil {
			return fmt.Errorf("the certificate of %q has no parent %q in the store", cn, parentCN)
		}
		if err := cert.CheckSignatureFrom(parent); err != nil {
			return fmt.Errorf("the certificate of %q is not signed by %q: %w", cn, parentCN, err)
		}
	}
	return nil
}

// strays returns the CA certificates the stores hold under a name the CA
// configuration does not give, and every CA key they hold. The configured names can change between
// boots (a renamed root): a store that holds a CA, or only its key, under its
// old name is not empty, and creating a new root over it would break the trust
// of every client that pinned the old one.
// verifyKeys checks that the signing key the backend holds for each
// configured identity is the key its certificate certifies. A key restored
// from another backup under the same key id passes every lookup, yet the CA
// could not issue a chain that verifies with it, so the CA is not adopted.
func (st caStore) verifyKeys(look caStoreLookup) error {
	if st.keys == nil {
		return nil
	}
	for i := range st.identities {
		cn := st.identities[i].Subject.CommonName
		cert := look.certs[cn]
		if cert == nil {
			return fmt.Errorf("the certificate of %q is not in the store", cn)
		}
		public, ok := look.publics[cn].(interface{ Equal(crypto.PublicKey) bool })
		if !ok {
			return fmt.Errorf("the signing key of %q has no comparable public key", cn)
		}
		if !public.Equal(cert.PublicKey) {
			return fmt.Errorf("the signing key of %q does not match its certificate", cn)
		}
	}
	return nil
}

// verifySigners checks, before certificates are written to the store, that
// the signing key the backend holds for each configured identity is the key
// the candidate certificate for it certifies. A candidate that names a key
// the runtime keystore does not hold (an older rotation's certificate) is
// refused while the store is still untouched.
func (st caStore) verifySigners(ctx context.Context, certs map[string]*x509.Certificate) error {
	look := caStoreLookup{certs: certs, publics: make(map[string]crypto.PublicKey, len(st.identities))}
	for i := range st.identities {
		id := &st.identities[i]
		cn := id.Subject.CommonName
		attrs, backend, err := st.keyBackend(ctx, id)
		if err != nil {
			return fmt.Errorf("look up the key backend of %q: %w", cn, err)
		}
		signer, err := backend.Signer(ctx, attrs)
		if err != nil {
			return fmt.Errorf("open the signing key of %q: %w", cn, err)
		}
		look.publics[cn] = signer.Public()
	}
	return st.verifyKeys(look)
}

func (st caStore) strays(ctx context.Context) ([]caStoreItem, error) {
	configured := make(map[string]bool, len(st.identities))
	for _, id := range st.identities {
		configured[id.Subject.CommonName] = true
	}
	certs, err := st.strayCerts(ctx, configured)
	if err != nil {
		return nil, err
	}
	keys, err := st.strayKeys(ctx, configured)
	if err != nil {
		return nil, err
	}
	return append(certs, keys...), nil
}

// strayCerts returns the CA certificates kept under a name not configured.
func (st caStore) strayCerts(ctx context.Context, configured map[string]bool) ([]caStoreItem, error) {
	if st.certIDs == nil {
		return nil, nil
	}
	ids, err := st.certIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the certificates of the CA store: %w", err)
	}
	var others []caStoreItem
	for _, id := range ids {
		name := unescapeStoreID(id)
		if configured[name] {
			continue
		}
		cert, certErr := st.certs.GetCertificate(name)
		if isCertNotFound(certErr) {
			continue // removed since it was listed
		}
		if certErr != nil {
			return nil, fmt.Errorf("look up the certificate %q of the CA store: %w", name, certErr)
		}
		if cert.IsCA {
			others = append(others, caStoreItem{kind: "CA certificate under another name", identity: cert.Subject.CommonName})
		}
	}
	return others, nil
}

// strayKeys returns every CA key kept in the backend of any configured
// identity, or in the node-local CA keystore, whatever its name or algorithm: a CA key whose certificate was
// lost is still a trust anchor clients may have pinned.
func (st caStore) strayKeys(ctx context.Context, configured map[string]bool) ([]caStoreItem, error) {
	if st.keys == nil {
		return nil, nil
	}
	caKeyTypes := make(map[xkmssdk.KeyType]bool)
	backends := make(map[xkmssdk.StoreType]xkmssdk.ServiceBackend)
	for i := range st.identities {
		attrs, backend, err := st.keyBackend(ctx, &st.identities[i])
		if err != nil {
			return nil, fmt.Errorf("look up the key backend of %q: %w", st.identities[i].Subject.CommonName, err)
		}
		caKeyTypes[attrs.KeyType] = true
		backends[attrs.StoreType] = backend
	}
	scans := make([]keyScan, 0, len(backends)+1)
	for storeType, backend := range backends {
		scans = append(scans, keyScan{name: string(storeType), backend: backend})
	}
	if st.localKeys != nil {
		scans = append(scans, keyScan{name: "node-local", backend: st.localKeys})
	}
	var others []caStoreItem
	seen := make(map[caStoreItem]bool)
	for _, scan := range scans {
		listed, err := scan.backend.ListKeys(ctx)
		if err != nil {
			return nil, fmt.Errorf("list the %s keys of the CA store: %w", scan.name, err)
		}
		for _, attrs := range listed {
			if attrs == nil || !caKeyTypes[attrs.KeyType] {
				continue
			}
			// Every CA key listed is evidence the store is occupied, a
			// configured name too: a CA key kept under the configured name
			// with another algorithm (the configured algorithm changed) is
			// missed by the lookup of the configured identity, yet it is the
			// trust anchor clients pinned.
			name := unescapeStoreID(attrs.CN)
			kind := "CA key under another name"
			if configured[name] {
				kind = "CA key"
			}
			item := caStoreItem{kind: kind, identity: name}
			if seen[item] {
				continue // the same key listed by two scans of one backend
			}
			seen[item] = true
			others = append(others, item)
		}
	}
	return others, nil
}

// keyScan is one keystore strayKeys lists, named for the refusal.
type keyScan struct {
	name    string
	backend xkmssdk.ServiceBackend
}

// unescapeStoreID returns the name behind an id the file storage lists: it
// keeps a certificate or key under its escaped file name
// ("QuicBaaS%20Root%20CA"), while the stores read it by name.
func unescapeStoreID(id string) string {
	name, err := url.PathUnescape(id)
	if err != nil {
		return id
	}
	return name
}

// certStoreIDs returns the certIDs of a caStore over certs: it lists the name
// the store keeps each certificate under (its Common Name, or the SPKI
// thumbprint of a certificate without one), escaped as unescapeStoreID
// expects. A certificate the store cannot read fails the listing.
func certStoreIDs(certs xkmssdk.CertStore) func(context.Context) ([]string, error) {
	return func(context.Context) ([]string, error) {
		held, err := certs.ListCertificates()
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(held))
		for _, cert := range held {
			name := cert.Subject.CommonName
			if name == "" {
				name = qrdbsdk.ComputeSPKIThumbprint(cert)
			}
			ids = append(ids, url.PathEscape(name))
		}
		return ids, nil
	}
}

// isCertNotFound reports whether a certificate lookup failed only because
// the certificate is not in the store.
func isCertNotFound(err error) bool {
	return errors.Is(err, xkmssdk.ErrStorageNotFound) || errors.Is(err, xkmssdk.ErrCertNotFound)
}

// loadOrCreateCA loads the CA from its store, or creates a new one only when
// the stores hold none of it.
//
// A CA that loads is adopted only when the store holds the certificate and
// the key of every identity the configuration names, each certificate is a CA
// certificate signed by its parent, and each signing key is the one its
// certificate certifies. Nothing else in the store is read on
// that path: a damaged issued certificate does not block a healthy CA.
//
// A CA is created only when Load reports no certificate and the stores hold
// no certificate or key of a configured identity, and no CA certificate or CA
// key under another name; a staged CA (the cluster CA) is never created here
// and is refused with ErrCAStoreUnloadable too. Anything else is refused with
// ErrCAStoreUnloadable naming what the store holds and lacks. It reports
// whether a new CA was created.
func loadOrCreateCA(ctx context.Context, ca xkmssdk.TrustedCA, store caStore) (bool, error) {
	loadErr := ca.Load(ctx)
	if loadErr == nil {
		look, err := store.configured(ctx)
		if err != nil {
			return false, fmt.Errorf("%w: %w", ErrCAStoreUnloadable, err)
		}
		if len(look.missing) > 0 {
			return false, fmt.Errorf("%w: the certificate authority loaded, but its store lacks: %s",
				ErrCAStoreUnloadable, joinCAStoreItems(look.missing))
		}
		if err := store.verifyHierarchy(look.certs); err != nil {
			return false, fmt.Errorf("%w: the certificate authority loaded, but %w", ErrCAStoreUnloadable, err)
		}
		if err := store.verifyKeys(look); err != nil {
			return false, fmt.Errorf("%w: the certificate authority loaded, but %w", ErrCAStoreUnloadable, err)
		}
		return false, nil
	}
	if !errors.Is(loadErr, xkmsacme.CAErrCertificateNotFound) {
		return false, refuseUnloadableCAStore(loadErr)
	}
	look, err := store.configured(ctx)
	if err != nil {
		return false, fmt.Errorf("%w: %w: %w", ErrCAStoreUnloadable, err, loadErr)
	}
	strays, err := store.strays(ctx)
	if err != nil {
		return false, fmt.Errorf("%w: %w: %w", ErrCAStoreUnloadable, err, loadErr)
	}
	look.found = append(look.found, strays...)
	if len(look.found) > 0 {
		return false, refusePartialCAStore(look.found, look.missing, loadErr)
	}
	if store.staged {
		return false, fmt.Errorf("%w: %w: the stores hold none of %s: %w",
			ErrCAStoreUnloadable, errCAHierarchyNotStaged, joinCAStoreItems(look.missing), loadErr)
	}
	if initErr := ca.Init(ctx); initErr != nil {
		return false, api.NewOperationFailedError("initialize certificate authority", initErr)
	}
	return true, nil
}

// refuseUnloadableCAStore returns the start-up error for a CA store that
// holds a CA which could not be loaded.
func refuseUnloadableCAStore(loadErr error) error {
	return fmt.Errorf("%w: %w", ErrCAStoreUnloadable, loadErr)
}

// refusePartialCAStore returns the start-up error for a CA store that holds
// part of a CA, listing what it holds and what is missing.
func refusePartialCAStore(found, missing []caStoreItem, loadErr error) error {
	if len(missing) == 0 {
		return refuseUnloadableCAStore(loadErr)
	}
	return fmt.Errorf("%w: the store holds part of a certificate authority: %s; missing: %s: %w",
		ErrCAStoreUnloadable, joinCAStoreItems(found), joinCAStoreItems(missing), loadErr)
}

// joinCAStoreItems names the items, comma-separated.
func joinCAStoreItems(items []caStoreItem) string {
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = item.String()
	}
	return strings.Join(names, ", ")
}
