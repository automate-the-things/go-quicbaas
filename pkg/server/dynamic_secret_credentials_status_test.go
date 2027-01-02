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

//go:build !integration && raft

package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/api/errclass"
	mcpwire "github.com/jeremyhahn/go-qrdb/pkg/api/mcp/wire"
	quicwire "github.com/jeremyhahn/go-qrdb/pkg/api/quic/wire"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/lease"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// fixedLeaseAnswer is a lease check that answers every generated credential
// with err.
type fixedLeaseAnswer struct{ err error }

func (f fixedLeaseAnswer) ValidateCredentialLease(context.Context, string) error { return f.err }

var _ service.DynamicCredentialLeaseValidator = fixedLeaseAnswer{}

var (
	nativeNotFound = nativeAnswer{
		class: errclass.NotFound,
		rest:  http.StatusNotFound,
		grpc:  codes.NotFound,
		quic:  quicwire.StatusNotFound,
		mcp:   mcpwire.CodeNotFound,
	}
	// go-qrdb leaves a storage failure unclassified, and every transport
	// answers that as an internal error.
	nativeInternal = nativeAnswer{
		class: errclass.Unclassified,
		rest:  http.StatusInternalServerError,
		grpc:  codes.Internal,
		quic:  quicwire.StatusError,
		mcp:   mcpwire.CodeInternal,
	}
)

// A direct read of a generated credential that is gone (its lease revoked or
// expired, or the credential destroyed) answers not found on every native
// transport, as the store answers a credential it does not hold, and not an
// internal error. A lease check that fails on storage stays an internal
// error. No answer carries the stored value.
func TestGuardCredentialServicer_GoneCredentialAnswersNotFound(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	tests := []struct {
		name  string
		err   error
		want  nativeAnswer
		found bool
	}{
		{"lease revoked", lease.NewLeaseRevokedError("Manager.Validate", "lease-1", time.Unix(1, 0)), nativeNotFound, true},
		{"lease expired", lease.NewLeaseExpiredError("Manager.Validate", "lease-1", time.Unix(1, 0)), nativeNotFound, true},
		{"credential destroyed", api.NewNotFoundByNameError("ValidateCredentialLease", "credential", dscCredID), nativeNotFound, true},
		{"lease store failure", api.NewStorageOperationError("ValidateCredentialLease", "read minted name", errors.New("disk")), nativeInternal, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := &Server{}
			srv.dynamicCredentialLeases = fixedLeaseAnswer{err: tc.err}
			fake, name := dscDirectReadFixture(t)
			guarded := srv.guardCredentialServicer(fake)

			reads := map[string]func() error{
				"retrieve": func() error { _, err := guarded.CredentialRetrieve(ctx, name); return err },
				"retrieve version": func() error {
					_, err := guarded.CredentialRetrieveVersion(ctx, name, 1)
					return err
				},
			}
			for verb, read := range reads {
				err := read()
				require.Errorf(t, err, "%s of a gone credential answered", verb)
				require.Equalf(t, tc.want, nativeAnswerFor(err), "%s: transport answer", verb)
				require.Equalf(t, tc.found, errors.Is(err, qrdbsdk.ErrCredentialNotFound), "%s: not-found class", verb)
				require.Falsef(t, strings.Contains(err.Error(), "first") || strings.Contains(err.Error(), "second"),
					"%s: the error carries the stored value", verb)
			}
		})
	}
}
