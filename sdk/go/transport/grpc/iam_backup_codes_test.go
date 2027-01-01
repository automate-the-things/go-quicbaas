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

package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestGenerateBackupCodes_ReturnsCodes pins that the generated codes reach the
// caller: the server replaces the user's codes on this call, so codes that are
// not returned here are lost.
func TestGenerateBackupCodes_ReturnsCodes(t *testing.T) {
	generate := func(t *testing.T, mfa *fakeMFAServer) ([]string, error) {
		t.Helper()
		srv := newHandlerServer(t, func(s *grpc.Server) {
			iampb.RegisterIAMServiceServer(s, &iampb.UnimplementedIAMServiceServer{})
			iampb.RegisterAuditServiceServer(s, &iampb.UnimplementedAuditServiceServer{})
			iampb.RegisterSessionServiceServer(s, &iampb.UnimplementedSessionServiceServer{})
			iampb.RegisterMFAServiceServer(s, mfa)
		})
		tr := &Transport{cfg: &transport.Config{Timeout: 5 * time.Second}, conn: srv.dial(t)}
		return iam.NewClient(tr).GenerateBackupCodes(context.Background(), "t1", "u1")
	}

	t.Run("codes are returned in order", func(t *testing.T) {
		codes, err := generate(t, &fakeMFAServer{})
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b", "c"}, codes)
	})

	t.Run("server failure returns no codes", func(t *testing.T) {
		codes, err := generate(t, &fakeMFAServer{fail: true})
		require.Error(t, err)
		assert.Empty(t, codes)
	})
}
