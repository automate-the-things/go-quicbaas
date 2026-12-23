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
	"context"
	"errors"
	"fmt"
	"net/http"
	"syscall"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrPlaintextIntrospection is the refusal of IntrospectionLivenessChecker to
// send a token to an introspection endpoint, or a redirect hop of it, that is
// not https. The token and any client credentials would cross the network in
// clear text. It is returned wrapped in a *LivenessCheckError and is never a
// store outage.
var ErrPlaintextIntrospection = errors.New("platformtoken: refusing to send the token to an introspection endpoint that is not https")

// TokenInactiveError indicates an online liveness check reported the token as
// inactive: it has been revoked, or its subject (user/service account) has been
// disabled. The token's signature, scopes, and expiry may all still be valid;
// liveness is the authoritative revocation/disablement signal that overrides a
// structurally valid token. Callers map this to 401.
type TokenInactiveError struct {
	// Subject is the token sub whose liveness check failed.
	Subject string
	// JTI is the token identifier (jti) whose liveness check failed, if present.
	JTI string
}

func (e *TokenInactiveError) Error() string {
	return fmt.Sprintf("platformtoken: token is inactive (revoked or subject disabled): sub=%q jti=%q", e.Subject, e.JTI)
}

// LivenessCheckError indicates the online liveness backend could not be reached
// or returned an unusable response. The validator treats this as a deny
// (fail-closed): a request must not be authorized when liveness cannot be
// confirmed in a mode that requires it.
type LivenessCheckError struct {
	// Cause is the wrapped underlying transport or decode error.
	Cause error
}

func (e *LivenessCheckError) Error() string {
	return fmt.Sprintf("platformtoken: liveness check failed: %v", e.Cause)
}

func (e *LivenessCheckError) Unwrap() error { return e.Cause }

// IsStoreUnavailable reports whether err is a liveness check that failed
// because the store could not answer: a *LivenessCheckError whose Cause is an
// unavailability. Those are a store outage (no leader, cluster not ready, a
// timeout or an unreachable store) and a caller answers them with a retryable
// 503 / Unavailable. A coded outage is found under any number of wrapping
// coded errors, an adapter's internal-error wrapper included.
//
// Every other liveness failure, including a store that answered "not found"
// (for example a deleted tenant), is false: the caller refuses it as an
// authentication failure. The match is positive, by type, so an error this
// does not recognise is never mistaken for an outage.
func IsStoreUnavailable(err error) bool {
	var lce *LivenessCheckError
	if !errors.As(err, &lce) || lce.Cause == nil {
		return false
	}
	cause := lce.Cause

	for e := cause; ; {
		var coded *qrdbsdk.QRDBError
		if !errors.As(e, &coded) {
			break
		}
		switch coded.Code {
		case qrdbsdk.ErrUnavailable, qrdbsdk.ErrLeaderNotAvailable, qrdbsdk.ErrClusterNotReady,
			qrdbsdk.ErrTimeout, qrdbsdk.ErrDeadlineExceeded:
			return true
		}
		if coded.Err == nil {
			break
		}
		e = coded.Err
	}
	var notLeader *qrdbsdk.NotLeaderError
	if errors.As(cause, &notLeader) {
		return true
	}
	var transportNotLeader *transport.NotLeaderError
	if errors.As(cause, &transportNotLeader) {
		return true
	}
	if st, ok := status.FromError(cause); ok {
		switch st.Code() {
		case codes.Unavailable, codes.DeadlineExceeded:
			return true
		}
	}
	// The HTTP introspection checker reports the server's own outage as a
	// non-200 status. Only gateway and unavailable answers mean "retry";
	// every other status, 500 and 401 included, stays a refusal.
	var ise *introspectionStatusError
	if errors.As(cause, &ise) {
		switch ise.status {
		case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
			return true
		}
	}
	// A refused connection means the introspection endpoint is down, which
	// says nothing about the token. Other transport, TLS and DNS failures
	// stay refusals.
	if errors.Is(cause, syscall.ECONNREFUSED) {
		return true
	}
	return errors.Is(cause, context.DeadlineExceeded)
}
