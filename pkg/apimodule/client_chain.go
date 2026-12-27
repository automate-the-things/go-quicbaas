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

package apimodule

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// IssuerVerifierResolver returns the issuer verifier of the node whose
// listeners deliver the module's requests (node.Node.IssuerVerifier). The
// module calls it when a request presents a client certificate, because the
// node builds its trust pool after the module is composed.
type IssuerVerifierResolver func() (qrdbsdk.IssuerVerifier, error)

// WithIssuerVerifier supplies the verifier that resolves a client certificate
// to its verified chain. The node's listeners verify a presented certificate
// against the node's trust pool during the handshake and leave
// tls.ConnectionState.VerifiedChains empty, so without this option a request
// that presents a certificate over such a listener is refused.
func WithIssuerVerifier(resolve IssuerVerifierResolver) Option {
	return func(m *Module) { m.resolveIssuerVerifier = resolve }
}

// ClientCertificateError reports a presented client certificate that did not
// resolve to a verified chain. The request is refused: a certificate that was
// presented is never treated as no certificate.
type ClientCertificateError struct {
	// Retryable is set when the trust state could not be consulted, so the
	// refusal is no verdict on the certificate.
	Retryable bool
	// Cause is the resolver's or the verifier's error.
	Cause error
}

// Error describes the refusal without naming the certificate.
func (e *ClientCertificateError) Error() string {
	if e.Retryable {
		return "quicbaas module: client certificate trust state unavailable"
	}
	return "quicbaas module: client certificate refused"
}

// Unwrap returns the underlying error.
func (e *ClientCertificateError) Unwrap() error { return e.Cause }

// ErrorCode classifies the refusal.
func (e *ClientCertificateError) ErrorCode() qberrors.ErrorCode {
	if e.Retryable {
		return qberrors.ErrUnavailable
	}
	return qberrors.ErrUnauthorized
}

// GRPCStatus answers Unauthenticated, or Unavailable for a retryable refusal.
func (e *ClientCertificateError) GRPCStatus() *status.Status {
	if e.Retryable {
		return status.New(codes.Unavailable, e.Error())
	}
	return status.New(codes.Unauthenticated, e.Error())
}

// writeHTTP answers 401, or 503 for a retryable refusal.
func (e *ClientCertificateError) writeHTTP(w http.ResponseWriter) {
	if e.Retryable {
		http.Error(w, "client certificate trust state unavailable", http.StatusServiceUnavailable)
		return
	}
	http.Error(w, "authentication failed", http.StatusUnauthorized)
}

// errNoIssuerVerifier is the cause when no verifier is available to ask.
var errNoIssuerVerifier = errors.New("no issuer verifier is available")

// resolveClientChain is the one place a client certificate becomes a verified
// chain. It returns state unchanged when it is nil, presents no certificate,
// or already carries a verified chain. Otherwise it returns a copy whose
// VerifiedChains go-qrdb derived with the node's issuer verifier; the
// certificate a reader takes from it is VerifiedChains[0][0]. Any failure is a
// *ClientCertificateError and the caller must refuse the request.
func resolveClientChain(ctx context.Context, state *tls.ConnectionState, resolve IssuerVerifierResolver) (*tls.ConnectionState, *ClientCertificateError) {
	if state == nil || len(state.PeerCertificates) == 0 || hasVerifiedChain(state) {
		return state, nil
	}
	if resolve == nil {
		return nil, &ClientCertificateError{Retryable: true, Cause: errNoIssuerVerifier}
	}
	verifier, err := resolve()
	if err != nil {
		return nil, &ClientCertificateError{Retryable: true, Cause: err}
	}
	if verifier == nil {
		return nil, &ClientCertificateError{Retryable: true, Cause: errNoIssuerVerifier}
	}
	chains, err := qrdbsdk.ResolveVerifiedChains(ctx, state, verifier)
	if err != nil {
		var unavailable *qrdbsdk.TrustStateUnavailableError
		return nil, &ClientCertificateError{Retryable: errors.As(err, &unavailable), Cause: err}
	}
	resolved := *state
	resolved.VerifiedChains = chains
	if !hasVerifiedChain(&resolved) {
		return nil, &ClientCertificateError{Cause: qrdbsdk.ErrInvalidClientCertificate}
	}
	return &resolved, nil
}

// hasVerifiedChain reports whether state carries a verified leaf.
func hasVerifiedChain(state *tls.ConnectionState) bool {
	return len(state.VerifiedChains) > 0 && len(state.VerifiedChains[0]) > 0
}

// resolveRequestChain returns r with its client certificate resolved: both
// r.TLS and, where the transport bound one, the context's TLS state carry the
// verified chain.
func resolveRequestChain(r *http.Request, resolve IssuerVerifierResolver) (*http.Request, *ClientCertificateError) {
	state, refusal := resolveClientChain(r.Context(), r.TLS, resolve)
	if refusal != nil {
		return nil, refusal
	}
	if state == r.TLS {
		return r, nil
	}
	ctx := r.Context()
	if qrdbsdk.TLSStateFromContext(ctx) != nil {
		ctx = qrdbsdk.WithTLSState(ctx, state)
	}
	out := r.WithContext(ctx)
	out.TLS = state
	return out, nil
}

// withResolvedChain returns next run on the request with its client
// certificate resolved. A presented certificate that does not resolve is
// refused without reaching next.
func withResolvedChain(next http.HandlerFunc, resolve IssuerVerifierResolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resolved, refusal := resolveRequestChain(r, resolve)
		if refusal != nil {
			refusal.writeHTTP(w)
			return
		}
		next(w, resolved)
	}
}

// resolvePeerChain returns ctx with the caller's client certificate resolved.
// gRPC carries the connection state in the peer's TLSInfo; the QUIC and socket
// transports bind it with qrdbsdk.WithTLSState. Whichever is present is
// replaced by the resolved state.
func resolvePeerChain(ctx context.Context, resolve IssuerVerifierResolver) (context.Context, error) {
	if p, ok := peer.FromContext(ctx); ok && p != nil {
		if info, isTLS := p.AuthInfo.(credentials.TLSInfo); isTLS {
			state, refusal := resolveClientChain(ctx, &info.State, resolve)
			if refusal != nil {
				return nil, refusal
			}
			if state == &info.State {
				return ctx, nil
			}
			info.State = *state
			resolved := *p
			resolved.AuthInfo = info
			ctx = peer.NewContext(ctx, &resolved)
			if qrdbsdk.TLSStateFromContext(ctx) != nil {
				ctx = qrdbsdk.WithTLSState(ctx, state)
			}
			return ctx, nil
		}
	}
	bound := qrdbsdk.TLSStateFromContext(ctx)
	state, refusal := resolveClientChain(ctx, bound, resolve)
	if refusal != nil {
		return nil, refusal
	}
	if state == bound {
		return ctx, nil
	}
	return qrdbsdk.WithTLSState(ctx, state), nil
}
