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
	"errors"
	"fmt"
	"net/url"
	"strings"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
)

// ErrCAStoreUnloadable is returned when start-up finds a CA store that holds a
// certificate authority, or part of one, that it could not load. Start-up
// refuses rather than creating a new CA; match it with errors.Is. The load
// failure is wrapped as the cause.
var ErrCAStoreUnloadable = errors.New("the CA store holds a certificate authority that could not be loaded; start refused")

// caStore is where a CA keeps what start-up looks for before it creates a
// CA: a certificate for each identity the CA configuration names and the
// root identity's key.
//
// keys resolves the key backend for a store type. When it is nil the root
// key is not looked for: the cluster CA's custody strategy shares one root
// key among all nodes, so a node that holds none of the CA's certificates
// still finds that key.
type caStore struct {
	identities []xkmssdk.TrustedCAIdentity
	certs      xkmssdk.CertStore
	keys       xkmssdk.TrustedCABackendForStoreFunc
	// certIDs lists the ids of every certificate the certificate store
	// holds, whatever its name, so a CA kept under a name the configuration
	// no longer gives is found. When it is nil no other name is looked for.
	certIDs func(context.Context) ([]string, error)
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

// contents looks for each item of the CA in the stores and returns those
// found and those missing. A lookup that fails other than with not-found
// returns an error: start-up cannot tell what the store holds.
func (st caStore) contents(ctx context.Context) (found, missing []caStoreItem, err error) {
	record := func(item caStoreItem, lookupErr error, notFound bool) error {
		switch {
		case lookupErr == nil:
			found = append(found, item)
		case notFound:
			missing = append(missing, item)
		default:
			return fmt.Errorf("look up the %s: %w", item, lookupErr)
		}
		return nil
	}

	var root *xkmssdk.TrustedCAIdentity
	for i := range st.identities {
		id := &st.identities[i]
		if id.IsRoot && root == nil {
			root = id
		}
		_, certErr := st.certs.GetCertificate(id.Subject.CommonName)
		notFound := errors.Is(certErr, xkmssdk.ErrStorageNotFound) || errors.Is(certErr, xkmssdk.ErrCertNotFound)
		if recErr := record(caStoreItem{kind: "certificate", identity: id.Subject.CommonName}, certErr, notFound); recErr != nil {
			return nil, nil, recErr
		}
	}

	others, othersErr := st.otherCAs(ctx)
	if othersErr != nil {
		return nil, nil, othersErr
	}
	found = append(found, others...)

	if st.keys == nil {
		return found, missing, nil
	}
	if root == nil {
		return nil, nil, errors.New("the CA configuration names no root identity")
	}
	item := caStoreItem{kind: "key", identity: root.Subject.CommonName}
	attrs, attrsErr := root.ToKeyAttributes()
	if attrsErr != nil {
		return nil, nil, fmt.Errorf("look up the %s: %w", item, attrsErr)
	}
	backend, backendErr := st.keys(root.Subject.CommonName, attrs.StoreType)
	if backendErr != nil {
		return nil, nil, fmt.Errorf("look up the %s: %w", item, backendErr)
	}
	_, keyErr := backend.GetKey(ctx, attrs)
	if recErr := record(item, keyErr, errors.Is(keyErr, xkmssdk.ErrBackendKeyNotFound)); recErr != nil {
		return nil, nil, recErr
	}
	return found, missing, nil
}


// otherCAs returns the CA certificates the certificate store holds under a
// name the CA configuration does not give. The configured names can change
// between boots (a renamed root): a store that holds a CA under its old name
// is not empty, and creating a new root over it would break the trust of
// every client that pinned the old one.
func (st caStore) otherCAs(ctx context.Context) ([]caStoreItem, error) {
	if st.certIDs == nil {
		return nil, nil
	}
	configured := make(map[string]bool, len(st.identities))
	for _, id := range st.identities {
		configured[id.Subject.CommonName] = true
	}
	ids, err := st.certIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the certificates of the CA store: %w", err)
	}
	var others []caStoreItem
	for _, id := range ids {
		// The file storage lists a certificate under its escaped file name
		// ("QuicBaaS%20Root%20CA"); the certificate store reads it by name.
		name, unescapeErr := url.PathUnescape(id)
		if unescapeErr != nil {
			name = id
		}
		if configured[name] {
			continue
		}
		cert, certErr := st.certs.GetCertificate(name)
		if errors.Is(certErr, xkmssdk.ErrStorageNotFound) || errors.Is(certErr, xkmssdk.ErrCertNotFound) {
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

// loadOrCreateCA loads the CA from its store and creates a new one only when
// the store holds none of it: no certificate of any identity the CA
// configuration names, no CA certificate under another name and no root key.
// A CA that loads is adopted only when its store holds the certificate of
// every identity the configuration names. A store that holds some of the CA but
// not all of it is refused with ErrCAStoreUnloadable naming what is missing,
// as is any load failure other than a certificate not found. It reports
// whether a new CA was created.
func loadOrCreateCA(ctx context.Context, ca xkmssdk.TrustedCA, store caStore) (bool, error) {
	loadErr := ca.Load(ctx)
	if loadErr == nil {
		// A CA can load without every identity it names: a CA that issues
		// from its root loads the root alone. Each named certificate must
		// still be in the store, or the CA is not adopted.
		_, missing, err := store.contents(ctx)
		if err != nil {
			return false, fmt.Errorf("%w: %w", ErrCAStoreUnloadable, err)
		}
		if len(missing) > 0 {
			return false, fmt.Errorf("%w: the certificate authority loaded, but its store lacks: %s",
				ErrCAStoreUnloadable, joinCAStoreItems(missing))
		}
		return false, nil
	}
	if !errors.Is(loadErr, xkmsacme.CAErrCertificateNotFound) {
		return false, refuseUnloadableCAStore(loadErr)
	}
	found, missing, err := store.contents(ctx)
	if err != nil {
		return false, fmt.Errorf("%w: %w: %w", ErrCAStoreUnloadable, err, loadErr)
	}
	if len(found) > 0 {
		return false, refusePartialCAStore(found, missing, loadErr)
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
