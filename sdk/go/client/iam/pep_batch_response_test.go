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

package iam

import (
	"context"
	"slices"
	"testing"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// batchAnswerRequest is a batch of three checks by different subjects.
func batchAnswerRequest(stopOnDeny bool) *CheckBatchRequest {
	return &CheckBatchRequest{
		Requests: []CheckRequest{
			{Subject: CheckSubject{ID: "alice"}, Action: "read", Resource: "doc-1"},
			{Subject: CheckSubject{ID: "bob"}, Action: "delete", Resource: "doc-1"},
			{Subject: CheckSubject{ID: "carol"}, Action: "read", Resource: "doc-2"},
		},
		StopOnDeny: stopOnDeny,
	}
}

func runBatchAnswer(t *testing.T, resp interface{}, req *CheckBatchRequest) (*CheckBatchResponse, error) {
	t.Helper()
	client := NewPEPClient(&mockPEPTransport{
		requestFunc: func(context.Context, string, string, interface{}) (interface{}, error) {
			return resp, nil
		},
	})
	return client.CheckBatch(context.Background(), req)
}

func batchAnswerResults(items ...interface{}) map[string]interface{} {
	return map[string]interface{}{"results": items}
}

func allowedOf(resp *CheckBatchResponse) []bool {
	got := make([]bool, 0, len(resp.Results))
	for _, r := range resp.Results {
		got = append(got, r.Allowed)
	}
	return got
}

// TestPEPClient_CheckBatch_ResultsInRequestOrder proves each result keeps the
// position of its request and its own decision.
func TestPEPClient_CheckBatch_ResultsInRequestOrder(t *testing.T) {
	resp, err := runBatchAnswer(t, batchAnswerResults(
		map[string]interface{}{"allowed": true, "matched_policy": "p1"},
		map[string]interface{}{"allowed": false, "reason": "no matching policy"},
		map[string]interface{}{"allowed": true, "matched_policy": "p2"},
	), batchAnswerRequest(false))
	if err != nil {
		t.Fatalf("CheckBatch: %v", err)
	}
	if got, want := allowedOf(resp), []bool{true, false, true}; !slices.Equal(got, want) {
		t.Fatalf("answers = %v, want %v", got, want)
	}
	wantEffects := []Effect{EffectAllow, EffectDeny, EffectAllow}
	for i, r := range resp.Results {
		if r.Effect != wantEffects[i] {
			t.Errorf("result %d effect = %v, want %v", i, r.Effect, wantEffects[i])
		}
	}
	if resp.Results[0].MatchedPolicy != "p1" || resp.Results[2].MatchedPolicy != "p2" {
		t.Errorf("matched policies = %q, %q; want p1, p2", resp.Results[0].MatchedPolicy, resp.Results[2].MatchedPolicy)
	}
	if resp.Results[1].Reason != "no matching policy" {
		t.Errorf("reason = %q, want the denial's reason", resp.Results[1].Reason)
	}
	if resp.AllAllowed || resp.AllowedCount != 2 || resp.DeniedCount != 1 {
		t.Errorf("totals = all %v, %d allowed, %d denied; want false, 2, 1", resp.AllAllowed, resp.AllowedCount, resp.DeniedCount)
	}
}

// TestPEPClient_CheckBatch_ResultWithoutDecision proves a result without a
// boolean allowed is a denial, never an allow.
func TestPEPClient_CheckBatch_ResultWithoutDecision(t *testing.T) {
	tests := []struct {
		name       string
		middle     map[string]interface{}
		wantReason string
	}{
		{name: "error entry", middle: map[string]interface{}{"error": "evaluation failed"}, wantReason: "evaluation failed"},
		{name: "reason wins over error", middle: map[string]interface{}{"reason": "no policy", "error": "evaluation failed"}, wantReason: "no policy"},
		{name: "empty entry", middle: map[string]interface{}{}},
		{name: "allowed not a bool", middle: map[string]interface{}{"allowed": "true"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := runBatchAnswer(t, batchAnswerResults(
				map[string]interface{}{"allowed": true},
				tc.middle,
				map[string]interface{}{"allowed": true},
			), batchAnswerRequest(false))
			if err != nil {
				t.Fatalf("CheckBatch: %v", err)
			}
			if got, want := allowedOf(resp), []bool{true, false, true}; !slices.Equal(got, want) {
				t.Fatalf("answers = %v, want %v", got, want)
			}
			if resp.Results[1].Effect != EffectDeny {
				t.Errorf("effect = %v, want deny", resp.Results[1].Effect)
			}
			if resp.Results[1].Reason != tc.wantReason {
				t.Errorf("reason = %q, want %q", resp.Results[1].Reason, tc.wantReason)
			}
			if resp.AllAllowed || resp.AllowedCount != 2 || resp.DeniedCount != 1 {
				t.Errorf("totals = all %v, %d allowed, %d denied; want false, 2, 1", resp.AllAllowed, resp.AllowedCount, resp.DeniedCount)
			}
		})
	}
}

// TestPEPClient_CheckBatch_UnplaceableResults proves an answer whose results
// cannot be matched to the requests is an error and returns no results.
func TestPEPClient_CheckBatch_UnplaceableResults(t *testing.T) {
	allow := map[string]interface{}{"allowed": true}
	deny := map[string]interface{}{"allowed": false}
	typed := func(allowed ...bool) *CheckBatchResponse {
		out := &CheckBatchResponse{}
		for _, a := range allowed {
			out.Results = append(out.Results, CheckResponse{Allowed: a})
		}
		return out
	}
	tests := []struct {
		name       string
		resp       interface{}
		stopOnDeny bool
	}{
		{name: "result not a map", resp: batchAnswerResults(allow, true, allow)},
		{name: "results missing", resp: map[string]interface{}{"evaluation_time_ns": float64(1)}},
		{name: "results of another type", resp: map[string]interface{}{"results": "allowed"}},
		{name: "results bool map", resp: map[string]interface{}{"results": map[string]bool{"doc-1": true, "doc-2": false, "doc-3": true}}},
		{name: "too few", resp: batchAnswerResults(allow, allow)},
		{name: "too many", resp: batchAnswerResults(allow, allow, allow, allow)},
		{name: "no results", resp: batchAnswerResults()},
		{name: "typed too few", resp: typed(true, true)},
		{name: "typed too many", resp: typed(true, true, true, true)},
		{name: "stop_on_deny short ending with an allow", resp: batchAnswerResults(allow, allow), stopOnDeny: true},
		{name: "stop_on_deny no results", resp: batchAnswerResults(), stopOnDeny: true},
		{name: "stop_on_deny too many", resp: batchAnswerResults(allow, deny, allow, deny), stopOnDeny: true},
		{name: "typed stop_on_deny short ending with an allow", resp: typed(true), stopOnDeny: true},
		{name: "short ending with a denial without stop_on_deny", resp: batchAnswerResults(allow, deny)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := runBatchAnswer(t, tc.resp, batchAnswerRequest(tc.stopOnDeny))
			if sdkerrors.Code(err) != sdkerrors.CodeInternal {
				t.Fatalf("got %v, want an internal error", err)
			}
			if resp != nil {
				t.Errorf("response = %+v, want nil", resp)
			}
		})
	}
}

// TestPEPClient_CheckBatch_StopOnDenyShortAnswer proves a StopOnDeny answer
// may end early with the first denial.
func TestPEPClient_CheckBatch_StopOnDenyShortAnswer(t *testing.T) {
	tests := []struct {
		name string
		resp interface{}
		want []bool
	}{
		{
			name: "map answer",
			resp: batchAnswerResults(map[string]interface{}{"allowed": true}, map[string]interface{}{"allowed": false}),
			want: []bool{true, false},
		},
		{
			name: "map answer ending with an undecided result",
			resp: batchAnswerResults(map[string]interface{}{"error": "evaluation failed"}),
			want: []bool{false},
		},
		{
			name: "typed answer",
			resp: &CheckBatchResponse{Results: []CheckResponse{{Allowed: false, Effect: EffectDeny}}},
			want: []bool{false},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := runBatchAnswer(t, tc.resp, batchAnswerRequest(true))
			if err != nil {
				t.Fatalf("CheckBatch: %v", err)
			}
			if got := allowedOf(resp); !slices.Equal(got, tc.want) {
				t.Errorf("answers = %v, want %v", got, tc.want)
			}
			if resp.AllAllowed {
				t.Error("AllAllowed = true, want false")
			}
		})
	}
}
