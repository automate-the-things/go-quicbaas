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

package mcp

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// pinErrors reports which typed PIN errors err carries.
type pinErrors struct {
	userTLS, userHost, soTLS, soHost bool
}

func pinErrorsOf(err error) pinErrors {
	var (
		userTLS  *PINRequiresTLSError
		userHost *PINForeignHostError
		soTLS    *qrdbtransport.SOPINRequiresTLSError
		soHost   *qrdbtransport.SOPINForeignHostError
	)
	return pinErrors{
		userTLS:  errors.As(err, &userTLS),
		userHost: errors.As(err, &userHost),
		soTLS:    errors.As(err, &soTLS),
		soHost:   errors.As(err, &soHost),
	}
}

// TestPINRedirectPolicy_RefusalKeepsTypedError pins that a redirect refused
// by the shared credential policy still carries the typed error of the PIN
// guards when the call carries a PIN, and none when it does not.
func TestPINRedirectPolicy_RefusalKeepsTypedError(t *testing.T) {
	boundRekey := func(tr *Transport) error {
		ctx, release, err := qrdbtransport.WithSOPIN(context.Background(), []byte(testSOPIN))
		if err != nil {
			return err
		}
		defer release()
		return boundPINRekey(ctx, tr)
	}
	noPIN := func(tr *Transport) error {
		return tr.BarrierInitialize(context.Background(), &qrdbtransport.BarrierInitializeRequest{
			Secret: []byte("pw"),
		})
	}
	calls := []struct {
		name         string
		bearer       string
		call         func(*Transport) error
		plain, other pinErrors
	}{
		{name: "user PIN, no bearer", call: userPINInitialize,
			plain: pinErrors{userTLS: true}, other: pinErrors{userHost: true}},
		{name: "user PIN, bearer", bearer: "test-bearer", call: userPINInitialize,
			plain: pinErrors{userTLS: true}, other: pinErrors{userHost: true}},
		{name: "bound SO PIN, bearer", bearer: "test-bearer", call: boundRekey,
			plain: pinErrors{soTLS: true}, other: pinErrors{soHost: true}},
		{name: "no PIN, bearer", bearer: "test-bearer", call: noPIN},
	}
	for _, tc := range calls {
		for _, plaintext := range []bool{true, false} {
			name, want := tc.name+" to another https host", tc.other
			if plaintext {
				name, want = tc.name+" to http", tc.plain
			}
			t.Run(name, func(t *testing.T) {
				target := &pinCounter{}
				targetSrv := httptest.NewUnstartedServer(target)
				if plaintext {
					targetSrv.Start()
				} else {
					targetSrv.StartTLS()
				}
				t.Cleanup(targetSrv.Close)
				front := httptest.NewTLSServer(redirectTool(mcpHandler(t), targetSrv.URL))
				t.Cleanup(front.Close)

				opts := []Option{WithHTTPClient(front.Client())}
				if tc.bearer != "" {
					opts = append(opts, WithAuthToken(tc.bearer))
				}
				tr, err := New(&transport.Config{Address: front.URL, Timeout: 5 * time.Second}, opts...)
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				t.Cleanup(func() { _ = tr.Close() })

				err = tc.call(tr)
				if !errors.Is(err, transport.ErrInsecureRedirect) {
					t.Fatalf("err = %v, want ErrInsecureRedirect", err)
				}
				if got := pinErrorsOf(err); got != want {
					t.Fatalf("typed PIN errors = %+v, want %+v (err = %v)", got, want, err)
				}
				if n := target.all.Load(); n != 0 {
					t.Fatalf("the redirect target received %d requests, want 0", n)
				}
			})
		}
	}
}
