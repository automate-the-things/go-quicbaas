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
	"errors"
	"fmt"

	xkmsca "github.com/jeremyhahn/go-xkms/pkg/ca"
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
