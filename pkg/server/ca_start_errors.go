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
	"strings"

	xkmsbackend "github.com/jeremyhahn/go-xkms/pkg/backend"
	xkmsca "github.com/jeremyhahn/go-xkms/pkg/ca"
	xkmscertstore "github.com/jeremyhahn/go-xkms/pkg/certstore"
	xkmsstorage "github.com/jeremyhahn/go-xkms/pkg/storage"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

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
		notFound := errors.Is(certErr, xkmsstorage.ErrNotFound) || errors.Is(certErr, xkmscertstore.ErrCertNotFound)
		if recErr := record(caStoreItem{kind: "certificate", identity: id.Subject.CommonName}, certErr, notFound); recErr != nil {
			return nil, nil, recErr
		}
	}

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
	if recErr := record(item, keyErr, errors.Is(keyErr, xkmsbackend.ErrKeyNotFound)); recErr != nil {
		return nil, nil, recErr
	}
	return found, missing, nil
}

// loadOrCreateCA loads the CA from its store and creates a new one only when
// the store holds none of it: no certificate of any identity the CA
// configuration names and no root key. A store that holds some of the CA but
// not all of it is refused with ErrCAStoreUnloadable naming what is missing,
// as is any load failure other than a certificate not found. It reports
// whether a new CA was created.
func loadOrCreateCA(ctx context.Context, ca xkmssdk.TrustedCA, store caStore) (bool, error) {
	loadErr := ca.Load(ctx)
	if loadErr == nil {
		return false, nil
	}
	if !errors.Is(loadErr, xkmsca.ErrCertificateNotFound) {
		return false, refuseUnloadableCAStore(loadErr)
	}
	found, missing, err := store.contents(ctx)
	if err != nil {
		return false, fmt.Errorf("%w: %w: %w", ErrCAStoreUnloadable, err, loadErr)
	}
	if len(found) > 0 {
		return false, refusePartialCAStore(missing, loadErr)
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
// part of a CA, listing what is missing.
func refusePartialCAStore(missing []caStoreItem, loadErr error) error {
	if len(missing) == 0 {
		return refuseUnloadableCAStore(loadErr)
	}
	names := make([]string, len(missing))
	for i, item := range missing {
		names[i] = item.String()
	}
	return fmt.Errorf("%w: the store holds part of the certificate authority; missing: %s: %w",
		ErrCAStoreUnloadable, strings.Join(names, ", "), loadErr)
}
