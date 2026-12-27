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

// Package clientflags holds the connection flags the example clients share.
package clientflags

import (
	"flag"
	"time"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

const (
	transportGRPC = "grpc"
	transportREST = "rest"
	transportQUIC = "quic"

	defaultAddress = "localhost:9443"
	requestTimeout = 30 * time.Second
)

// Flags holds the values of the connection flags.
type Flags struct {
	// Transport is the transport protocol: grpc, rest or quic.
	Transport string

	// Address is the server address.
	Address string

	// CACert is the PEM file of the CA that issued the server certificate.
	// Empty means the system trust store.
	CACert string

	// Token is the bearer token. Empty means none is sent.
	Token string
}

// Register registers the connection flags on fs. The returned Flags hold the
// values once fs is parsed.
func Register(fs *flag.FlagSet) *Flags {
	f := &Flags{}
	fs.StringVar(&f.Transport, "transport", transportGRPC, "Transport protocol (grpc, rest, quic)")
	fs.StringVar(&f.Address, "address", defaultAddress, "Server address (https://host:port for rest)")
	fs.StringVar(&f.CACert, "ca-cert", "", "PEM file of the CA that issued the server certificate (default: the system trust store)")
	fs.StringVar(&f.Token, "token", "", "Bearer token (optional)")
	return f
}

// Options returns the client options the flags ask for. The connection always
// uses TLS and verifies the server certificate.
func (f *Flags) Options() ([]quicbaas.Option, error) {
	opts := []quicbaas.Option{
		quicbaas.WithTimeout(requestTimeout),
		quicbaas.WithTLS(quicbaas.TLSConfig{CAFile: f.CACert}),
	}
	if f.Token != "" {
		opts = append(opts, quicbaas.WithAuthToken(f.Token))
	}
	switch f.Transport {
	case transportGRPC:
		// gRPC is the client's default transport.
	case transportREST:
		opts = append(opts, quicbaas.WithREST())
	case transportQUIC:
		opts = append(opts, quicbaas.WithQUIC())
	default:
		return nil, &qberrors.MessageError{Message: "unknown transport \"" + f.Transport + "\": use grpc, rest or quic"}
	}
	return opts, nil
}
