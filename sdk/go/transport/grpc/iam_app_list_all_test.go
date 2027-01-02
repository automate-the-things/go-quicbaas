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
	"fmt"
	"sync"
	"testing"

	"google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// appListServer serves total clients, sliced by the request's Offset and
// Limit as the IAM server does (Limit 0 means 100), with pageCap as the
// largest page it returns.
type appListServer struct {
	iampb.UnimplementedIAMServiceServer

	total             int
	pageCap           int
	continuationTotal bool // report one past the page while more follow
	ignoreOffset      bool // always serve the first page, reporting more
	failFrom          int  // fail every request from this one on; 0 never fails

	mu     sync.Mutex
	limits []int32
}

func (s *appListServer) ListApps(_ context.Context, req *iampb.ListAppsRequest) (*iampb.ListAppsResponse, error) {
	s.mu.Lock()
	s.limits = append(s.limits, req.Limit)
	n := len(s.limits)
	s.mu.Unlock()
	if err := failErr(s.failFrom > 0 && n >= s.failFrom); err != nil {
		return nil, err
	}

	limit := int(req.Limit)
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, s.pageCap)
	lo := min(int(req.Offset), s.total)
	if s.ignoreOffset {
		lo = 0
	}
	hi := min(lo+limit, s.total)

	total := s.total
	switch {
	case s.ignoreOffset:
		total = int(req.Offset) + s.total + 1
	case s.continuationTotal && hi < s.total:
		total = hi + 1
	}
	resp := &iampb.ListAppsResponse{Total: int32(total)}
	for i := lo; i < hi; i++ {
		resp.Apps = append(resp.Apps, &iampb.Application{ClientId: fmt.Sprintf("c-%04d", i), Name: fmt.Sprintf("app-%04d", i)})
	}
	return resp, nil
}

func (s *appListServer) requestLimits() []int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int32(nil), s.limits...)
}

// listApps sends one App List call for tenant t1 through the handler.
func listApps(t *testing.T, srv *appListServer, req map[string]interface{}) (interface{}, error) {
	t.Helper()
	h := newIAMHandler(newHandlerServer(t, func(s *grpc.Server) {
		iampb.RegisterIAMServiceServer(s, srv)
	}).dial(t))
	return h.handleRequest(context.Background(), "quicbaas.IAM.App", "List", req)
}

// requireAppsOnce fails unless resp holds clients c-0000 to c-<total-1>, each
// once, and reports that number as its total.
func requireAppsOnce(t *testing.T, resp interface{}, total int) {
	t.Helper()
	list, ok := resp.(*iam.ListAppsResponse)
	if !ok {
		t.Fatalf("response is %T, want *iam.ListAppsResponse", resp)
	}
	if len(list.Applications) != total {
		t.Fatalf("listed %d clients, want %d", len(list.Applications), total)
	}
	if list.TotalCount != total {
		t.Errorf("TotalCount = %d, want %d", list.TotalCount, total)
	}
	seen := make(map[string]bool, total)
	for _, app := range list.Applications {
		if seen[app.ClientID] {
			t.Fatalf("client %s listed twice", app.ClientID)
		}
		seen[app.ClientID] = true
	}
	for i := 0; i < total; i++ {
		if id := fmt.Sprintf("c-%04d", i); !seen[id] {
			t.Fatalf("client %s is missing", id)
		}
	}
}

// TestIAMAppList_GRPC_ReturnsEveryClient checks that a list request without a
// page size returns the whole list and not the server's first page.
func TestIAMAppList_GRPC_ReturnsEveryClient(t *testing.T) {
	cases := []struct {
		name string
		srv  *appListServer
	}{
		{"0", &appListServer{total: 0, pageCap: 1000}},
		{"1", &appListServer{total: 1, pageCap: 1000}},
		{"100", &appListServer{total: 100, pageCap: 1000}},
		{"250", &appListServer{total: 250, pageCap: 1000}},
		{"2300", &appListServer{total: 2300, pageCap: 1000}},
		{"250 with page cap 100", &appListServer{total: 250, pageCap: 100, continuationTotal: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := listApps(t, tc.srv, map[string]interface{}{"tenant_id": "t1"})
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			requireAppsOnce(t, resp, tc.srv.total)
		})
	}
}

// TestIAMAppList_GRPC_EndsWhenOffsetIgnored checks that a server repeating the
// same page and always reporting more does not keep the call going forever.
func TestIAMAppList_GRPC_EndsWhenOffsetIgnored(t *testing.T) {
	srv := &appListServer{total: 50, pageCap: 1000, ignoreOffset: true}
	resp, err := listApps(t, srv, map[string]interface{}{"tenant_id": "t1"})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	requireAppsOnce(t, resp, 50)
	if got := len(srv.requestLimits()); got != 2 {
		t.Errorf("sent %d requests, want 2", got)
	}
}

// TestIAMAppList_GRPC_PageErrorReturnsNoList checks that a failure on a later
// page is returned without the clients already read.
func TestIAMAppList_GRPC_PageErrorReturnsNoList(t *testing.T) {
	srv := &appListServer{total: 2300, pageCap: 1000, failFrom: 2}
	resp, err := listApps(t, srv, map[string]interface{}{"tenant_id": "t1"})
	if err == nil {
		t.Fatal("List returned no error for a failed second page")
	}
	if resp != nil {
		t.Errorf("List returned %T with the error, want nil", resp)
	}
}

// TestIAMAppList_GRPC_PageSizeSendsOneRequest checks that a caller asking for
// a page size still gets that one page.
func TestIAMAppList_GRPC_PageSizeSendsOneRequest(t *testing.T) {
	srv := &appListServer{total: 250, pageCap: 1000}
	resp, err := listApps(t, srv, map[string]interface{}{
		"tenant_id": "t1", "request": map[string]interface{}{"page_size": 5},
	})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	list, ok := resp.(*iam.ListAppsResponse)
	if !ok {
		t.Fatalf("response is %T, want *iam.ListAppsResponse", resp)
	}
	if len(list.Applications) != 5 {
		t.Errorf("listed %d clients, want 5", len(list.Applications))
	}
	if list.TotalCount != 250 {
		t.Errorf("TotalCount = %d, want the server's 250", list.TotalCount)
	}
	if limits := srv.requestLimits(); len(limits) != 1 || limits[0] != 5 {
		t.Errorf("request limits = %v, want [5]", limits)
	}
}
