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
	"net/http/httptest"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestIsStoreUnavailable(t *testing.T) {
	live := func(cause error) error { return &LivenessCheckError{Cause: cause} }
	coded := func(code qrdbsdk.ErrorCode) error { return &qrdbsdk.QRDBError{Code: code} }
	// internal is the shape an adapter gives an error it does not
	// recognise: an ErrInternal coded error wrapping the original cause.
	internal := func(inner error) error {
		return &qrdbsdk.QRDBError{Code: qrdbsdk.ErrInternal, Op: "iam.user.qrdb.get", Err: inner}
	}
	// introspect returns the error the HTTP introspection checker gives
	// when the endpoint answers with code.
	introspect := func(code int) error {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
		}))
		defer srv.Close()
		_, err := NewIntrospectionLivenessChecker(srv.URL, srv.Client()).CheckLiveness(context.Background(), "tok", nil)
		if err == nil {
			t.Fatalf("CheckLiveness against HTTP %d = nil error, want one", code)
		}
		return err
	}
	// refused checks a token against an introspection endpoint that is no
	// longer listening: the server's address and client are taken, then it
	// is closed.
	refused := func() error {
		srv := httptest.NewTLSServer(http.NotFoundHandler())
		addr, client := srv.URL, srv.Client()
		srv.Close()
		_, err := NewIntrospectionLivenessChecker(addr, client).CheckLiveness(context.Background(), "tok", nil)
		if err == nil {
			t.Fatal("CheckLiveness against a closed endpoint = nil error, want one")
		}
		return err
	}
	// plaintext checks a token against a plain http endpoint, which the
	// checker refuses before sending anything.
	plaintext := func() error {
		srv := httptest.NewServer(http.NotFoundHandler())
		defer srv.Close()
		_, err := NewIntrospectionLivenessChecker(srv.URL, srv.Client()).CheckLiveness(context.Background(), "tok", nil)
		if !errors.Is(err, ErrPlaintextIntrospection) {
			t.Fatalf("CheckLiveness against plain http = %v, want ErrPlaintextIntrospection", err)
		}
		return err
	}
	// insecureRedirect checks a token against an https endpoint that
	// redirects to plain http, which the checker refuses to follow.
	insecureRedirect := func() error {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://"+r.Host+"/introspect", http.StatusTemporaryRedirect)
		}))
		defer srv.Close()
		_, err := NewIntrospectionLivenessChecker(srv.URL, srv.Client()).CheckLiveness(context.Background(), "tok", nil)
		if !errors.Is(err, sdktransport.ErrInsecureRedirect) {
			t.Fatalf("CheckLiveness redirected to http = %v, want ErrInsecureRedirect", err)
		}
		return err
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"unavailable", live(coded(qrdbsdk.ErrUnavailable)), true},
		{"leader not available", live(coded(qrdbsdk.ErrLeaderNotAvailable)), true},
		{"cluster not ready", live(coded(qrdbsdk.ErrClusterNotReady)), true},
		{"timeout", live(coded(qrdbsdk.ErrTimeout)), true},
		{"deadline exceeded code", live(coded(qrdbsdk.ErrDeadlineExceeded)), true},
		{"wrapped coded cause", live(fmt.Errorf("get: %w", coded(qrdbsdk.ErrLeaderNotAvailable))), true},
		{"sdk not leader", live(&qrdbsdk.NotLeaderError{}), true},
		{"transport not leader", live(&transport.NotLeaderError{}), true},
		{"grpc unavailable", live(status.Error(codes.Unavailable, "x")), true},
		{"grpc deadline exceeded", live(status.Error(codes.DeadlineExceeded, "x")), true},
		{"context deadline", live(context.DeadlineExceeded), true},
		{"wrapped liveness error", fmt.Errorf("x: %w", live(coded(qrdbsdk.ErrUnavailable))), true},
		{"internal-wrapped unavailable", live(internal(coded(qrdbsdk.ErrUnavailable))), true},
		{"internal-wrapped leader not available", live(internal(coded(qrdbsdk.ErrLeaderNotAvailable))), true},
		{"internal-wrapped cluster not ready", live(internal(coded(qrdbsdk.ErrClusterNotReady))), true},
		{"internal-wrapped timeout", live(internal(coded(qrdbsdk.ErrTimeout))), true},
		{"internal-wrapped deadline exceeded code", live(internal(coded(qrdbsdk.ErrDeadlineExceeded))), true},
		{"internal-wrapped then fmt-wrapped", live(fmt.Errorf("liveness: %w", internal(coded(qrdbsdk.ErrLeaderNotAvailable)))), true},
		{"internal-wrapped twice", live(internal(internal(coded(qrdbsdk.ErrLeaderNotAvailable)))), true},
		{"internal-wrapped sdk not leader", live(internal(&qrdbsdk.NotLeaderError{})), true},
		{"internal-wrapped grpc unavailable", live(internal(status.Error(codes.Unavailable, "x"))), true},
		{"internal-wrapped context deadline", live(internal(context.DeadlineExceeded)), true},
		{"introspection HTTP 503", introspect(http.StatusServiceUnavailable), true},
		{"introspection HTTP 502", introspect(http.StatusBadGateway), true},
		{"introspection HTTP 504", introspect(http.StatusGatewayTimeout), true},
		{"introspection connection refused", refused(), true},

		{"nil", nil, false},
		{"non-liveness unavailable", coded(qrdbsdk.ErrUnavailable), false},
		{"non-liveness plain", errors.New("boom"), false},
		{"nil cause", live(nil), false},
		{"plain cause", live(errors.New("boom")), false},
		{"not found code", live(coded(qrdbsdk.ErrNotFound)), false},
		{"grpc not found", live(status.Error(codes.NotFound, "x")), false},
		{"grpc permission denied", live(status.Error(codes.PermissionDenied, "x")), false},
		{"context canceled", live(context.Canceled), false},
		{"token inactive", &TokenInactiveError{Subject: "u1"}, false},
		{"internal-wrapped nil", live(internal(nil)), false},
		{"internal-wrapped plain", live(internal(errors.New("boom"))), false},
		{"internal-wrapped not found code", live(internal(coded(qrdbsdk.ErrNotFound))), false},
		{"internal code", live(coded(qrdbsdk.ErrInternal)), false},
		{"introspection HTTP 500", introspect(http.StatusInternalServerError), false},
		{"introspection HTTP 401", introspect(http.StatusUnauthorized), false},
		{"introspection over plain http refused", plaintext(), false},
		{"introspection redirect to http refused", insecureRedirect(), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsStoreUnavailable(tt.err); got != tt.want {
				t.Errorf("IsStoreUnavailable(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
