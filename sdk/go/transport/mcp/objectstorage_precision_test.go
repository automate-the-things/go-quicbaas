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

package mcp

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"

	objclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// Object IDs are seeded from UnixNano, above 2^53: the client returns the
// exact ID the put tool answered, so two adjacent IDs stay distinct.
func TestTransport_Request_ObjectIDAbove2To53RoundTrips(t *testing.T) {
	base := uint64(1)<<53 + 1
	next := base
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	srv.AddTool(mcpgo.NewTool("quicbaas_object_put"), func(_ context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		id := next
		next++
		return mcpgo.NewToolResultText(`{"key":"docs:a","object_id":` + strconv.FormatUint(id, 10) + `,"size":1,"version":1}`), nil
	})
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	defer httpSrv.Close()

	tr, err := New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer tr.Close()

	for _, want := range []uint64{base, base + 1} {
		result, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", "PutObject",
			&objclient.PutObjectRequest{Key: "docs:a", Value: []byte("x")})
		if err != nil {
			t.Fatalf("PutObject: %v", err)
		}
		put, ok := result.(*objclient.PutObjectResponse)
		if !ok || put.ObjectID != want {
			t.Errorf("PutObject answered %T %+v, want object id %d", result, result, want)
		}
	}
}

// A json.Number above math.MaxInt64 still reads as its uint64 value.
func TestGetResultUint64_JSONNumberAboveMaxInt64(t *testing.T) {
	const token = "18446744073709551615"
	if got := getResultUint64(map[string]interface{}{"id": json.Number(token)}, "id"); got != 18446744073709551615 {
		t.Errorf("getResultUint64(%s) = %d", token, got)
	}
}
