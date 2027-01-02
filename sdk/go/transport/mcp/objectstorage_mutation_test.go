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
	"sync/atomic"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"

	osclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	osadmin "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorageadmin"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// newUnavailableObjectToolServer serves tool, which always fails with the
// retryable MCPServiceUnavailable code, and counts its calls.
func newUnavailableObjectToolServer(t *testing.T, tool string) (*transport.Config, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	srv.AddTool(mcpgo.NewTool(tool), func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		calls.Add(1)
		res := mcpgo.NewToolResultError("reply lost")
		res.StructuredContent = ToolError{Code: MCPServiceUnavailable}
		return res, nil
	})
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)
	return &transport.Config{
		Address:         httpSrv.URL,
		Timeout:         5 * time.Second,
		MaxRetries:      3,
		RetryBackoff:    time.Millisecond,
		MaxRetryBackoff: time.Millisecond,
	}, &calls
}

// Every object mutation is sent once even when the error is retryable: a
// replay after a lost reply could undo or repeat a write the server already
// made.
func TestRequest_ObjectMutationsAreSentOnce(t *testing.T) {
	cases := []struct {
		tool   string
		method string
		req    interface{}
	}{
		{"quicbaas_object_delete", "DeleteObject", &osclient.DeleteObjectRequest{Key: "ns:a", TenantID: "t1", Permanent: true}},
		{"quicbaas_object_put", "PutObject", &osclient.PutObjectRequest{Key: "ns:a", TenantID: "t1", Value: []byte("v")}},
		{"quicbaas_object_copy", "CopyObject", &osclient.CopyObjectRequest{SourceKey: "ns:a", DestinationKey: "ns:b", TenantID: "t1"}},
		{"quicbaas_object_replicate", "ReplicateObject", &osclient.ReplicateObjectRequest{Key: "ns:a", Targets: []string{"s2"}, TenantID: "t1"}},
		{"quicbaas_object_migrate", "MigrateObject", &osclient.MigrateObjectRequest{Key: "ns:a", TargetBackend: "s2", TenantID: "t1"}},
		{"quicbaas_object_archive", "ArchiveObject", &osclient.ArchiveObjectRequest{Key: "ns:a", TenantID: "t1"}},
		{"quicbaas_object_restore", "RestoreObject", &osclient.RestoreObjectRequest{Key: "ns:a", TenantID: "t1"}},
		{"quicbaas_object_set_policy", "SetObjectPolicy", &osclient.SetObjectPolicyRequest{Key: "ns:a", TenantID: "t1"}},
		{"quicbaas_object_set_tenant_quotas", "SetTenantQuotas", &osclient.SetTenantQuotasRequest{TenantID: "t1", MaxObjectCount: 10}},
		{"quicbaas_object_batch_put", "BatchPutObjects", &osclient.BatchPutObjectsRequest{Objects: []*osclient.PutObjectRequest{{Key: "ns:a", TenantID: "t1", Value: []byte("v")}}}},
		{"quicbaas_object_batch_delete", "BatchDeleteObjects", &osclient.BatchDeleteObjectsRequest{Keys: []string{"ns:a"}, TenantID: "t1"}},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			cfg, calls := newUnavailableObjectToolServer(t, tc.tool)
			tr, err := New(cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer tr.Close()

			if _, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", tc.method, tc.req); err == nil {
				t.Fatal("expected the unavailable error")
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("%s called %d times, want exactly 1", tc.tool, got)
			}
		})
	}
}

// Object reads keep the configured retry policy.
func TestRequest_ObjectReadsRetry(t *testing.T) {
	cfg, calls := newUnavailableObjectToolServer(t, "quicbaas_object_get")
	tr, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer tr.Close()

	if _, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", "GetObject", &osclient.GetObjectRequest{Key: "ns:a", TenantID: "t1"}); err == nil {
		t.Fatal("expected the unavailable error")
	}
	if got := calls.Load(); got != 4 {
		t.Errorf("quicbaas_object_get called %d times, want 4 (1 + 3 retries)", got)
	}
}

// A call by full tool name keeps the object retry rule whatever service it
// names: a put is sent once, a get is repeated. The admin and the object
// transfer tools keep the configured retry policy in both forms.
func TestRequest_FullObjectToolNameRetryRule(t *testing.T) {
	for _, tc := range []struct {
		tool, service, method string
		want                  int32
	}{
		{"quicbaas_object_put", "quicbaas.Tools", "quicbaas_object_put", 1},
		{"quicbaas_object_delete", "", "quicbaas_object_delete", 1},
		{"quicbaas_object_get", "quicbaas.Tools", "quicbaas_object_get", 4},
		{"quicbaas_object_admin_run_gc", "quicbaas.Tools", "quicbaas_object_admin_run_gc", 4},
		{"quicbaas_object_admin_run_gc", "quicbaas.ObjectStorageAdmin", "RunGarbageCollection", 4},
		{"quicbaas_object_transfer_fetch", "quicbaas.Tools", "quicbaas_object_transfer_fetch", 4},
	} {
		t.Run(tc.service+"/"+tc.method, func(t *testing.T) {
			cfg, calls := newUnavailableObjectToolServer(t, tc.tool)
			tr, err := New(cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			t.Cleanup(func() { _ = tr.Close() })
			var req interface{} = map[string]interface{}{"key": "ns:a"}
			if tc.method == "RunGarbageCollection" {
				req = &osadmin.RunGarbageCollectionRequest{Backends: []string{"b1"}}
			}
			if _, err := tr.Request(context.Background(), tc.service, tc.method, req); err == nil {
				t.Fatal("expected the unavailable error")
			}
			if got := calls.Load(); got != tc.want {
				t.Errorf("%s called %d times, want %d", tc.tool, got, tc.want)
			}
		})
	}
}

// A delete without Permanent is refused before the tool is called: the server
// reads an absent permanent argument as leave to remove every copy.
func TestRequest_ObjectNotPermanentDeleteKeepsObject(t *testing.T) {
	for tool, del := range map[string]func(osclient.Client) error{
		"quicbaas_object_delete": func(c osclient.Client) error {
			_, err := c.DeleteObject(context.Background(), &osclient.DeleteObjectRequest{Key: "ns:a", TenantID: "t1"})
			return err
		},
		"quicbaas_object_batch_delete": func(c osclient.Client) error {
			_, err := c.BatchDeleteObjects(context.Background(), &osclient.BatchDeleteObjectsRequest{Keys: []string{"ns:a"}, TenantID: "t1"})
			return err
		},
	} {
		t.Run(tool, func(t *testing.T) {
			cfg, calls := newUnavailableObjectToolServer(t, tool)
			tr, err := New(cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			t.Cleanup(func() { _ = tr.Close() })
			if err := del(osclient.NewClient(tr)); !sdkerrors.IsInvalidInput(err) {
				t.Errorf("got %v, want an invalid-input refusal", err)
			}
			if n := calls.Load(); n != 0 {
				t.Errorf("the server was called %d times, want 0", n)
			}
		})
	}
}

// Every ObjectStorage verb the MCP transport maps onto a tool is a read that
// may be retried or a mutation that is sent once, never both and never
// neither. A verb added to objectStorageMethodToTool fails here until it is
// placed in mcpObjectStorageReads or in sentOnce below.
func TestObjectStorageVerbs_AreClassified(t *testing.T) {
	sentOnce := map[string]bool{
		"PutObject": true, "DeleteObject": true, "CopyObject": true,
		"ReplicateObject": true, "MigrateObject": true, "ArchiveObject": true,
		"RestoreObject": true, "SetObjectPolicy": true, "SetTenantQuotas": true,
		"BatchPutObjects": true, "BatchDeleteObjects": true,
	}
	for _, read := range mcpObjectStorageReads {
		if sentOnce[read] {
			t.Errorf("%s is both a read and sent once", read)
		}
		if _, ok := objectStorageMethodToTool[read]; !ok {
			t.Errorf("read %s maps onto no MCP tool", read)
		}
	}
	for method := range objectStorageMethodToTool {
		read := isMCPObjectStorageRead(method)
		if !read && !sentOnce[method] {
			t.Errorf("%s is in neither mcpObjectStorageReads nor the sent-once list", method)
		}
		if mutation := !mayRepeatMCPTool(ToolName("quicbaas.ObjectStorage", method)); mutation != sentOnce[method] {
			t.Errorf("%s is sent once = %v, want %v", method, mutation, sentOnce[method])
		}
	}
}

// MaxRetries counts retries after the first attempt: 0 calls the tool once
// and 3 calls it four times. 0 is not replaced by a default.
func TestRequest_ObjectGetMaxRetries(t *testing.T) {
	for _, tc := range []struct {
		maxRetries int
		want       int32
	}{{0, 1}, {3, 4}} {
		cfg, calls := newUnavailableObjectToolServer(t, "quicbaas_object_get")
		cfg.MaxRetries = tc.maxRetries
		tr, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		_, err = tr.Request(context.Background(), "quicbaas.ObjectStorage", "GetObject", &osclient.GetObjectRequest{Key: "ns:a", TenantID: "t1"})
		_ = tr.Close()
		if err == nil {
			t.Fatalf("MaxRetries %d: GetObject succeeded against an unavailable tool", tc.maxRetries)
		}
		if got := calls.Load(); got != tc.want {
			t.Errorf("MaxRetries %d: quicbaas_object_get called %d times, want %d", tc.maxRetries, got, tc.want)
		}
	}
}
