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

package platformtoken

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"testing"
)

func TestRequireCertificateBinding(t *testing.T) {
	bound, other := &x509.Certificate{Raw: []byte("bound")}, &x509.Certificate{Raw: []byte("other")}
	sum := sha256.Sum256(bound.Raw)
	binding := &Confirmation{X5TS256: base64.RawURLEncoding.EncodeToString(sum[:])}
	with := func(cert *x509.Certificate) *tls.ConnectionState {
		return &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
	}
	for name, tc := range map[string]struct {
		state  *tls.ConnectionState
		cnf    *Confirmation
		refuse bool
	}{
		"its certificate":     {with(bound), binding, false},
		"another certificate": {with(other), binding, true},
		"no certificate":      {&tls.ConnectionState{}, binding, true},
		"no TLS":              {nil, binding, true},
		"no confirmation":     {nil, nil, false},
		"no binding":          {nil, &Confirmation{}, false},
	} {
		err := RequireCertificateBinding(tc.state, tc.cnf)
		var refused *CertificateBindingError
		if errors.As(err, &refused) != tc.refuse || (err != nil) != tc.refuse {
			t.Errorf("%s: err = %v, want refused = %t", name, err, tc.refuse)
		}
	}
}
