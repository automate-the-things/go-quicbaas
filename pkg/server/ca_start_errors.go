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

	xkmsca "github.com/jeremyhahn/go-xkms/pkg/ca"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
)

// ErrCAStoreUnloadable is returned when start-up finds a CA store that holds a
// certificate authority it could not load. Start-up refuses rather than
// creating a new CA; match it with errors.Is. The load failure is wrapped as
// the cause.
var ErrCAStoreUnloadable = errors.New("the CA store holds a certificate authority that could not be loaded; start refused")

// caStoreHoldsNoCA reports whether a CA Load error means the store holds no
// CA at all, the one case in which start-up may create a new one.
func caStoreHoldsNoCA(loadErr error) bool {
	return errors.Is(loadErr, xkmsca.ErrCertificateNotFound)
}

// refuseUnloadableCAStore returns the start-up error for a CA store that
// holds a CA which could not be loaded.
func refuseUnloadableCAStore(loadErr error) error {
	return fmt.Errorf("%w: %w", ErrCAStoreUnloadable, loadErr)
}

// caStore is where a CA keeps what start-up looks for before it creates a
// CA: a certificate for each identity the CA configuration names and the
// root identity's key.
type caStore struct {
	identities []xkmssdk.TrustedCAIdentity
	certs      xkmssdk.CertStore
	keys       xkmssdk.TrustedCABackendForStoreFunc
}

// loadOrCreateCA loads the CA from its store and creates a new one only when
// the store holds none of it. It reports whether a new CA was created.
func loadOrCreateCA(ctx context.Context, ca xkmssdk.TrustedCA, _ caStore) (bool, error) {
	loadErr := ca.Load(ctx)
	if loadErr == nil {
		return false, nil
	}
	if !caStoreHoldsNoCA(loadErr) {
		return false, refuseUnloadableCAStore(loadErr)
	}
	if initErr := ca.Init(ctx); initErr != nil {
		return false, api.NewOperationFailedError("initialize certificate authority", initErr)
	}
	return true, nil
}
