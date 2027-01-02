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
	"time"

	"github.com/jeremyhahn/go-xkms/pkg/netguard"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

const (
	// clientKeySetDialTimeout bounds the dial, the TLS handshake and the wait
	// for the response headers of a read of a client's jwks_uri.
	clientKeySetDialTimeout = 5 * time.Second
	// clientKeySetMaxHeaderBytes caps the response headers of such a read.
	clientKeySetMaxHeaderBytes = 64 << 10
	// clientKeySetMaxIdleConns caps the connections kept to clients' servers.
	clientKeySetMaxIdleConns = 16
	// clientKeySetIdleConnTimeout is how long an idle connection is kept.
	clientKeySetIdleConnTimeout = time.Minute
)

// clientKeySetTransport returns the transport the self_signed_tls_client_auth
// authenticator reads a client's jwks_uri with. It refuses reserved and
// internal addresses, by number or by name, at the dial: a client registers
// the address, so it must not reach the server's own network.
func clientKeySetTransport() iam.ClientKeySetTransport {
	return iam.ClientKeySetTransport{
		Transport: netguard.GuardedTransport(netguard.TransportConfig{
			Allow:                  nil,
			DialTimeout:            clientKeySetDialTimeout,
			TLSHandshakeTimeout:    clientKeySetDialTimeout,
			ResponseHeaderTimeout:  clientKeySetDialTimeout,
			MaxResponseHeaderBytes: clientKeySetMaxHeaderBytes,
			MaxIdleConns:           clientKeySetMaxIdleConns,
			IdleConnTimeout:        clientKeySetIdleConnTimeout,
		}),
		AddressRefused: func(err error) bool {
			var refused *netguard.AddressNotPermittedError
			return errors.As(err, &refused)
		},
	}
}
