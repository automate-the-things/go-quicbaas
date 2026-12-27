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
	"testing"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// TestSDLCConverters_ClusteringSurvivesARebind is the gRPC half of the rebind
// regression for the clustering policy: a bind replaces the record, so a
// mapper that dropped `disabled` would turn an operator's disabled clustering
// back on at the next rebind.
func TestSDLCConverters_ClusteringSurvivesARebind(t *testing.T) {
	binding := &sdlc.ProjectBinding{
		ProjectID:  "p1",
		Clustering: sdlc.ClusteringPolicy{Disabled: true, MaxSize: 3},
	}
	back := bindingFromProto(bindingToProto(binding))
	if back.Clustering != binding.Clustering {
		t.Fatalf("round trip: clustering %+v, want %+v", back.Clustering, binding.Clustering)
	}
	if zero := bindingFromProto(bindingToProto(&sdlc.ProjectBinding{ProjectID: "p"})); zero.Clustering != (sdlc.ClusteringPolicy{}) {
		t.Fatalf("the default did not survive as the default: %+v", zero.Clustering)
	}
}

// TestSDLCConverters_TheOpenPRCapSurvivesARebind (SF-TR-01): a bind replaces
// the whole record, so a converter that dropped open_pr_cap would leave a
// rebound project with no cap, refused on its next write. An unset cap stays
// unset: nothing on the wire fills in a default.
func TestSDLCConverters_TheOpenPRCapSurvivesARebind(t *testing.T) {
	wire := bindingToProto(&sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3})
	if wire.GetOpenPrCap() != 3 {
		t.Fatalf("to proto: open_pr_cap = %d, want 3", wire.GetOpenPrCap())
	}
	if back := bindingFromProto(wire); back.OpenPRCap != 3 {
		t.Fatalf("round trip: open_pr_cap = %d, want 3", back.OpenPRCap)
	}
	if unset := bindingFromProto(&pb.ProjectBinding{ProjectId: "p"}); unset.OpenPRCap != 0 {
		t.Fatalf("an unset cap came back as %d, want 0 (no default)", unset.OpenPRCap)
	}
}

// TestSDLCProto_TheRetiredTrainFieldIsReserved proves the binding message no
// longer carries the retired merge_train setting (SF-TR-01) and reserves its
// number and name, so neither is reused with another meaning.
func TestSDLCProto_TheRetiredTrainFieldIsReserved(t *testing.T) {
	desc := (&pb.ProjectBinding{}).ProtoReflect().Descriptor()
	if f := desc.Fields().ByNumber(17); f != nil {
		t.Fatalf("ProjectBinding field 17 = %s, want none", f.Name())
	}
	if f := desc.Fields().ByName("merge_train"); f != nil {
		t.Fatalf("ProjectBinding still carries merge_train")
	}
	if !desc.ReservedRanges().Has(17) || !desc.ReservedNames().Has("merge_train") {
		t.Fatalf("ProjectBinding does not reserve 17 and merge_train")
	}
}
