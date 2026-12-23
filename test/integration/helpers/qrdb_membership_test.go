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

//go:build integration

package helpers

import (
	"context"
	"errors"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestShardView_RecognisesGoQRDBRefusals checks that a refusal go-qrdb's own
// client reports as a transport.RequestError carrying the gRPC code is one
// the SDK's predicates recognise, with the cause still wrapped, and that any
// other code is neither.
func TestShardView_RecognisesGoQRDBRefusals(t *testing.T) {
	tests := map[string]struct {
		code          codes.Code
		forbidden     bool
		unauthorized  bool
		wantNotQBCode bool
	}{
		"permission denied": {code: codes.PermissionDenied, forbidden: true},
		"unauthenticated":   {code: codes.Unauthenticated, unauthorized: true},
		"unavailable":       {code: codes.Unavailable, wantNotQBCode: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			cause := &qrdbtransport.RequestError{
				Method:     "/qrdb.v1.QRDBService/Peers",
				StatusCode: int(tt.code),
				Err:        errors.New("refused by the node"),
			}
			tc := newFakeCluster(&fakeMembership{err: cause})

			view, err := shardView(context.Background(), tc.MembershipClients[0], 1)
			require.Error(t, err)
			assert.Nil(t, view)
			assert.Equal(t, tt.forbidden, sdkerrors.IsForbidden(err), "IsForbidden(%v)", err)
			assert.Equal(t, tt.unauthorized, sdkerrors.IsUnauthorized(err), "IsUnauthorized(%v)", err)
			if tt.wantNotQBCode {
				assert.Equal(t, sdkerrors.CodeUnknown, sdkerrors.Code(err))
			}

			var reqErr *qrdbtransport.RequestError
			require.ErrorAs(t, err, &reqErr, "the go-qrdb cause stays wrapped")
			assert.Same(t, cause, reqErr)
		})
	}
}

// TestRecognisedRefusal_LeavesOtherErrorsAlone checks that an error that is
// not go-qrdb's RequestError is returned as it is.
func TestRecognisedRefusal_LeavesOtherErrorsAlone(t *testing.T) {
	plain := errors.New("connection reset")
	assert.Same(t, plain, recognisedRefusal("Members", plain))
}
