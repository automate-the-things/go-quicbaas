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

// rpc_missing_session_test.go covers markMissingSession: the server's
// HTTP 400 "Missing session ID" answer is reported as a terminated session
// only when the raw transport holds no session, and every other error passes
// through unchanged with its cause.

package mcp

import (
	stderrors "errors"
	"fmt"
	"testing"

	mcptransport "github.com/mark3labs/mcp-go/client/transport"
)

// sessionIDTransport is a raw MCP transport whose only implemented method is
// GetSessionId; markMissingSession calls nothing else.
type sessionIDTransport struct {
	mcptransport.Interface
	id string
}

func (s sessionIDTransport) GetSessionId() string { return s.id }

func TestMarkMissingSession(t *testing.T) {
	missing := fmt.Errorf("request failed with status 400: Missing session ID")
	other := fmt.Errorf("request failed with status 400: Bad Request")
	terminated := fmt.Errorf("send: %w", mcptransport.ErrSessionTerminated)

	tests := []struct {
		name           string
		sessionID      string
		err            error
		wantNil        bool
		wantTerminated bool
		wantSame       bool
	}{
		{name: "nil error stays nil", err: nil, wantNil: true},
		{name: "no session and missing-session answer is terminated", err: missing, wantTerminated: true},
		{name: "live session and missing-session answer is not terminated", sessionID: "sess-1", err: missing, wantSame: true},
		{name: "no session and another 400 is not terminated", err: other, wantSame: true},
		{name: "already terminated passes through unchanged", err: terminated, wantTerminated: true, wantSame: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := markMissingSession(sessionIDTransport{id: tc.sessionID}, tc.err)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("markMissingSession(nil) = %v, want nil", got)
				}
				return
			}
			if IsSessionTerminated(got) != tc.wantTerminated {
				t.Fatalf("IsSessionTerminated(%v) = %v, want %v", got, !tc.wantTerminated, tc.wantTerminated)
			}
			if tc.wantSame && got != tc.err {
				t.Fatalf("markMissingSession changed the error: got %v, want %v", got, tc.err)
			}
			if !stderrors.Is(got, tc.err) {
				t.Fatalf("markMissingSession lost the cause: %v does not wrap %v", got, tc.err)
			}
		})
	}
}
