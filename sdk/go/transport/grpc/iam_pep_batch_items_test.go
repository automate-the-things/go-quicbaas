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

package grpc

import (
	"context"
	stderrors "errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// pepItemsServer records every wire CheckBatch request in order and decides
// each resource from the subject, tenant, roles, action, context and resource
// of its request together. reply, when set, answers instead.
type pepItemsServer struct {
	iampb.UnimplementedPEPServiceServer
	mu    sync.Mutex
	reqs  []*iampb.CheckBatchRequest
	reply func(call int, req *iampb.CheckBatchRequest) (*iampb.CheckBatchResponse, error)
}

func (s *pepItemsServer) CheckBatch(_ context.Context, req *iampb.CheckBatchRequest) (*iampb.CheckBatchResponse, error) {
	s.mu.Lock()
	call := len(s.reqs)
	s.reqs = append(s.reqs, proto.Clone(req).(*iampb.CheckBatchRequest))
	s.mu.Unlock()
	if s.reply != nil {
		return s.reply(call, req)
	}
	results := make([]bool, 0, len(req.GetResources()))
	for _, resource := range req.GetResources() {
		allowed := pepItemsAllowed(req, resource)
		results = append(results, allowed)
		if !allowed && req.GetStopOnDeny() {
			break
		}
	}
	return &iampb.CheckBatchResponse{Results: results, EvaluationTimeNs: 10}, nil
}

func (s *pepItemsServer) recorded() []*iampb.CheckBatchRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reqs)
}

// pepItemsAllowed allows only alice, in tenant t1 with the reader role,
// reading a doc- resource from region eu.
func pepItemsAllowed(req *iampb.CheckBatchRequest, resource string) bool {
	sub := req.GetSubject()
	return sub.GetId() == "alice" &&
		sub.GetTenantId() == "t1" &&
		slices.Equal(sub.GetRoles(), []string{"reader"}) &&
		req.GetAction() == "read" &&
		req.GetContext()["region"] == "eu" &&
		strings.HasPrefix(resource, "doc-")
}

func newPEPItemsHandler(t *testing.T, fake *pepItemsServer) *iamHandler {
	t.Helper()
	srv := newHandlerServer(t, func(s *grpc.Server) {
		iampb.RegisterPEPServiceServer(s, fake)
	})
	return newIAMHandler(srv.dial(t))
}

// pepItemsBatch wraps a batch the way the SDK PEP client does.
func pepItemsBatch(stopOnDeny bool, items ...iam.CheckRequest) interface{} {
	return &struct {
		Request *iam.CheckBatchRequest `json:"request"`
	}{Request: &iam.CheckBatchRequest{Requests: items, StopOnDeny: stopOnDeny}}
}

// pepItemsBase is an item the double allows; each variant changes one value.
func pepItemsBase(resource string) iam.CheckRequest {
	return iam.CheckRequest{
		Subject:  iam.CheckSubject{ID: "alice", TenantID: "t1", Roles: []string{"reader"}},
		Action:   "read",
		Resource: resource,
		Context:  map[string]interface{}{"region": "eu"},
	}
}

// pepItemsWire is the wire request the handler sends for the item.
func pepItemsWire(item iam.CheckRequest, stopOnDeny bool, resources ...string) *iampb.CheckBatchRequest {
	tenant := item.Subject.TenantID
	if item.TenantID != "" {
		tenant = item.TenantID
	}
	ctx := make(map[string]string, len(item.Context))
	for k, v := range item.Context {
		ctx[k] = v.(string)
	}
	return &iampb.CheckBatchRequest{
		Subject:    &iampb.Subject{Id: item.Subject.ID, TenantId: tenant, Roles: item.Subject.Roles},
		Action:     item.Action,
		Resources:  resources,
		Context:    ctx,
		StopOnDeny: stopOnDeny,
	}
}

func runPEPItemsBatch(t *testing.T, h *iamHandler, req interface{}) (*iam.CheckBatchResponse, error) {
	t.Helper()
	out, err := h.handleRequest(context.Background(), "quicbaas.IAM.PEP", "CheckBatch", req)
	if err != nil {
		if out != nil {
			t.Errorf("response = %v, want nil on error", out)
		}
		return nil, err
	}
	resp, ok := out.(*iam.CheckBatchResponse)
	if !ok {
		t.Fatalf("response type %T, want *iam.CheckBatchResponse", out)
	}
	return resp, nil
}

func assertPEPItemsAnswers(t *testing.T, resp *iam.CheckBatchResponse, want []bool) {
	t.Helper()
	got := make([]bool, 0, len(resp.Results))
	allowed, denied := 0, 0
	for i, r := range resp.Results {
		got = append(got, r.Allowed)
		wantEffect := iam.EffectDeny
		if r.Allowed {
			wantEffect = iam.EffectAllow
			allowed++
		} else {
			denied++
		}
		if r.Effect != wantEffect {
			t.Errorf("result %d effect = %v, want %v", i, r.Effect, wantEffect)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("answers = %v, want %v", got, want)
	}
	if resp.AllowedCount != allowed || resp.DeniedCount != denied {
		t.Errorf("counts = %d allowed %d denied, want %d and %d", resp.AllowedCount, resp.DeniedCount, allowed, denied)
	}
	if resp.AllAllowed != (denied == 0) {
		t.Errorf("AllAllowed = %v, want %v", resp.AllAllowed, denied == 0)
	}
}

func assertPEPItemsWire(t *testing.T, got, want []*iampb.CheckBatchRequest) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("RPCs = %d, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Errorf("RPC %d = %v, want %v", i, got[i], want[i])
		}
	}
}

// TestIAMHandler_PEPCheckBatch_DecidesEachItem proves every item is decided
// with its own subject, roles, tenant, action and context: the middle item
// differs from its neighbours in one value only and is denied on it.
func TestIAMHandler_PEPCheckBatch_DecidesEachItem(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*iam.CheckRequest)
	}{
		{name: "subject id", mutate: func(r *iam.CheckRequest) { r.Subject.ID = "bob" }},
		{name: "subject roles", mutate: func(r *iam.CheckRequest) { r.Subject.Roles = []string{"guest"} }},
		{name: "tenant", mutate: func(r *iam.CheckRequest) { r.TenantID = "t2" }},
		{name: "action", mutate: func(r *iam.CheckRequest) { r.Action = "delete" }},
		{name: "context", mutate: func(r *iam.CheckRequest) { r.Context = map[string]interface{}{"region": "us"} }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := &pepItemsServer{}
			h := newPEPItemsHandler(t, fake)

			first, last := pepItemsBase("doc-1"), pepItemsBase("doc-1")
			middle := pepItemsBase("doc-1")
			tc.mutate(&middle)

			resp, err := runPEPItemsBatch(t, h, pepItemsBatch(false, first, middle, last))
			if err != nil {
				t.Fatalf("CheckBatch: %v", err)
			}
			assertPEPItemsAnswers(t, resp, []bool{true, false, true})
			if resp.TotalEvaluationTimeNs != 30 {
				t.Errorf("evaluation time = %d, want 30", resp.TotalEvaluationTimeNs)
			}
			assertPEPItemsWire(t, fake.recorded(), []*iampb.CheckBatchRequest{
				pepItemsWire(first, false, "doc-1"),
				pepItemsWire(middle, false, "doc-1"),
				pepItemsWire(last, false, "doc-1"),
			})
		})
	}
}

// TestIAMHandler_PEPCheckBatch_GroupsConsecutiveItems proves only neighbours
// with an equal subject, action and context share an RPC, in request order.
func TestIAMHandler_PEPCheckBatch_GroupsConsecutiveItems(t *testing.T) {
	a := func(resource string) iam.CheckRequest { return pepItemsBase(resource) }
	b := func(resource string) iam.CheckRequest {
		r := pepItemsBase(resource)
		r.Subject.ID = "bob"
		return r
	}
	tests := []struct {
		name  string
		items []iam.CheckRequest
		want  []bool
		wire  []*iampb.CheckBatchRequest
	}{
		{
			name:  "equal neighbours share one RPC",
			items: []iam.CheckRequest{a("doc-1"), a("secret"), a("doc-2")},
			want:  []bool{true, false, true},
			wire:  []*iampb.CheckBatchRequest{pepItemsWire(a(""), false, "doc-1", "secret", "doc-2")},
		},
		{
			name:  "A B A sends three",
			items: []iam.CheckRequest{a("doc-1"), b("doc-2"), a("doc-3")},
			want:  []bool{true, false, true},
			wire: []*iampb.CheckBatchRequest{
				pepItemsWire(a(""), false, "doc-1"),
				pepItemsWire(b(""), false, "doc-2"),
				pepItemsWire(a(""), false, "doc-3"),
			},
		},
		{
			name:  "runs keep request order",
			items: []iam.CheckRequest{a("doc-1"), a("doc-2"), b("doc-3"), b("doc-4"), a("secret")},
			want:  []bool{true, true, false, false, false},
			wire: []*iampb.CheckBatchRequest{
				pepItemsWire(a(""), false, "doc-1", "doc-2"),
				pepItemsWire(b(""), false, "doc-3", "doc-4"),
				pepItemsWire(a(""), false, "secret"),
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := &pepItemsServer{}
			h := newPEPItemsHandler(t, fake)
			resp, err := runPEPItemsBatch(t, h, pepItemsBatch(false, tc.items...))
			if err != nil {
				t.Fatalf("CheckBatch: %v", err)
			}
			assertPEPItemsAnswers(t, resp, tc.want)
			assertPEPItemsWire(t, fake.recorded(), tc.wire)
		})
	}
}

// TestIAMHandler_PEPCheckBatch_StopOnDenyAcrossGroups proves a denial that
// ends a group under stop_on_deny sends no later group.
func TestIAMHandler_PEPCheckBatch_StopOnDenyAcrossGroups(t *testing.T) {
	other := pepItemsBase("doc-3")
	other.Action = "write"
	items := []iam.CheckRequest{pepItemsBase("doc-1"), pepItemsBase("secret"), other}

	t.Run("stop_on_deny sends no second RPC", func(t *testing.T) {
		fake := &pepItemsServer{}
		h := newPEPItemsHandler(t, fake)
		resp, err := runPEPItemsBatch(t, h, pepItemsBatch(true, items...))
		if err != nil {
			t.Fatalf("CheckBatch: %v", err)
		}
		assertPEPItemsAnswers(t, resp, []bool{true, false})
		assertPEPItemsWire(t, fake.recorded(), []*iampb.CheckBatchRequest{
			pepItemsWire(items[0], true, "doc-1", "secret"),
		})
	})
	t.Run("without stop_on_deny every group is sent", func(t *testing.T) {
		fake := &pepItemsServer{}
		h := newPEPItemsHandler(t, fake)
		resp, err := runPEPItemsBatch(t, h, pepItemsBatch(false, items...))
		if err != nil {
			t.Fatalf("CheckBatch: %v", err)
		}
		assertPEPItemsAnswers(t, resp, []bool{true, false, false})
		assertPEPItemsWire(t, fake.recorded(), []*iampb.CheckBatchRequest{
			pepItemsWire(items[0], false, "doc-1", "secret"),
			pepItemsWire(other, false, "doc-3"),
		})
	})
}

// TestIAMHandler_PEPCheckBatch_MalformedItem proves a malformed item, first
// or in the middle, refuses the whole batch before any RPC.
func TestIAMHandler_PEPCheckBatch_MalformedItem(t *testing.T) {
	good := map[string]interface{}{"subject": map[string]interface{}{"id": "alice"}, "action": "read", "resource": "doc-1"}
	kinds := []struct {
		name string
		item interface{}
	}{
		{name: "not a map", item: "alice reads doc-1"},
		{name: "no subject", item: map[string]interface{}{"action": "read", "resource": "doc-1"}},
		{name: "subject without id", item: map[string]interface{}{"subject": map[string]interface{}{"tenant_id": "t1"}, "action": "read", "resource": "doc-1"}},
		{name: "subject with empty id", item: map[string]interface{}{"subject": map[string]interface{}{"id": ""}, "action": "read", "resource": "doc-1"}},
		{name: "no action", item: map[string]interface{}{"subject": map[string]interface{}{"id": "alice"}, "resource": "doc-1"}},
		{name: "no resource", item: map[string]interface{}{"subject": map[string]interface{}{"id": "alice"}, "action": "read"}},
	}
	for _, kind := range kinds {
		for _, index := range []int{0, 1} {
			name := kind.name + " first"
			items := []interface{}{kind.item, good, good}
			if index == 1 {
				name = kind.name + " in the middle"
				items = []interface{}{good, kind.item, good}
			}
			t.Run(name, func(t *testing.T) {
				fake := &pepItemsServer{}
				h := newPEPItemsHandler(t, fake)
				_, err := runPEPItemsBatch(t, h, map[string]interface{}{"request": map[string]interface{}{"requests": items}})
				if !sdkerrors.IsInvalidInput(err) {
					t.Fatalf("got %v, want an invalid input error", err)
				}
				var qb *sdkerrors.QBError
				if !stderrors.As(err, &qb) || qb.Context["request_index"] != index {
					t.Errorf("request_index = %v, want %d", qb.Context["request_index"], index)
				}
				if n := len(fake.recorded()); n != 0 {
					t.Errorf("RPCs = %d, want none", n)
				}
			})
		}
	}

	for _, tc := range []struct {
		name     string
		requests interface{}
	}{
		{name: "requests of another type", requests: "alice reads doc-1"},
		{name: "empty requests", requests: []interface{}{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &pepItemsServer{}
			h := newPEPItemsHandler(t, fake)
			_, err := runPEPItemsBatch(t, h, map[string]interface{}{"request": map[string]interface{}{"requests": tc.requests}})
			if !sdkerrors.IsInvalidInput(err) {
				t.Fatalf("got %v, want an invalid input error", err)
			}
			if n := len(fake.recorded()); n != 0 {
				t.Errorf("RPCs = %d, want none", n)
			}
		})
	}
}

// TestIAMHandler_PEPCheckBatch_WrongResultCount proves an answer whose number
// of results does not match the group's resources is an error, not a batch.
func TestIAMHandler_PEPCheckBatch_WrongResultCount(t *testing.T) {
	other := pepItemsBase("doc-3")
	other.Subject.ID = "bob"
	twoItems := []iam.CheckRequest{pepItemsBase("doc-1"), pepItemsBase("doc-2")}
	tests := []struct {
		name       string
		items      []iam.CheckRequest
		stopOnDeny bool
		reply      func(call int) []bool
	}{
		{name: "no result", items: twoItems, reply: func(int) []bool { return nil }},
		{name: "one too few", items: twoItems, reply: func(int) []bool { return []bool{true} }},
		{name: "one too many", items: twoItems, reply: func(int) []bool { return []bool{true, true, true} }},
		{name: "stop_on_deny short answer ends with an allow", items: twoItems, stopOnDeny: true, reply: func(int) []bool { return []bool{true} }},
		{name: "stop_on_deny no result", items: twoItems, stopOnDeny: true, reply: func(int) []bool { return []bool{} }},
		{
			name:  "second group short after a full first group",
			items: append(slices.Clone(twoItems), other),
			reply: func(call int) []bool {
				if call == 0 {
					return []bool{true, true}
				}
				return nil
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := &pepItemsServer{reply: func(call int, _ *iampb.CheckBatchRequest) (*iampb.CheckBatchResponse, error) {
				return &iampb.CheckBatchResponse{Results: tc.reply(call)}, nil
			}}
			h := newPEPItemsHandler(t, fake)
			resp, err := runPEPItemsBatch(t, h, pepItemsBatch(tc.stopOnDeny, tc.items...))
			if sdkerrors.Code(err) != sdkerrors.CodeInternal {
				t.Fatalf("got %v, want an internal error", err)
			}
			if resp != nil {
				t.Errorf("response = %v, want nil", resp)
			}
		})
	}
}

// TestIAMHandler_PEPCheckBatch_LaterGroupFails proves an RPC error in a later
// group fails the whole call with no partial answer.
func TestIAMHandler_PEPCheckBatch_LaterGroupFails(t *testing.T) {
	other := pepItemsBase("doc-2")
	other.Subject.ID = "bob"
	fake := &pepItemsServer{reply: func(call int, _ *iampb.CheckBatchRequest) (*iampb.CheckBatchResponse, error) {
		if call == 1 {
			return nil, status.Error(codes.PermissionDenied, "denied")
		}
		return &iampb.CheckBatchResponse{Results: []bool{true}}, nil
	}}
	h := newPEPItemsHandler(t, fake)
	resp, err := runPEPItemsBatch(t, h, pepItemsBatch(false, pepItemsBase("doc-1"), other))
	if !sdkerrors.IsForbidden(err) {
		t.Fatalf("got %v, want a Forbidden error", err)
	}
	if resp != nil {
		t.Errorf("response = %v, want nil", resp)
	}
	if n := len(fake.recorded()); n != 2 {
		t.Errorf("RPCs = %d, want 2", n)
	}
}
