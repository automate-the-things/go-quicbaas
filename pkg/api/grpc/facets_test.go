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
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// sdlcProtoPath is the import path of the SDLC profile's proto. The engine
// protos must not name it (SPEC row engine-profiles, item 5).
const sdlcProtoPath = "api/proto/sdlc.proto"

// TestEngineProtosDoNotImportSDLC reads the compiled file descriptors of the
// orchestrator, project and account protos: none imports sdlc.proto, and the
// facet counts they carry are the neutral quicbaas.common.v1.FacetCounts.
func TestEngineProtosDoNotImportSDLC(t *testing.T) {
	engine := []protoreflect.FileDescriptor{
		pb.File_api_proto_orchestrator_proto,
		pb.File_api_proto_project_proto,
		pb.File_api_proto_account_proto,
	}
	for _, fd := range engine {
		imports := fd.Imports()
		for i := 0; i < imports.Len(); i++ {
			if got := imports.Get(i).Path(); got == sdlcProtoPath {
				t.Errorf("%s imports %s", fd.Path(), got)
			}
		}
	}

	fc := (&pb.FacetCounts{}).ProtoReflect().Descriptor()
	if got, want := fc.FullName(), protoreflect.FullName("quicbaas.common.v1.FacetCounts"); got != want {
		t.Errorf("FacetCounts full name = %s, want %s", got, want)
	}
	if got, want := fc.ParentFile().Path(), "api/proto/facets.proto"; got != want {
		t.Errorf("FacetCounts is declared in %s, want %s", got, want)
	}

	// Every facets map the engine and SDLC responses carry names the neutral
	// message, so no response keeps a second FacetCounts.
	responses := []proto.Message{
		&pb.ListProjectsResponse{},
		&pb.ListAccountsResponse{},
		&pb.ListTasksResponse{},
		&pb.ListAttentionResponse{},
	}
	for _, m := range responses {
		md := m.ProtoReflect().Descriptor()
		f := md.Fields().ByName("facets")
		if f == nil {
			t.Errorf("%s has no facets field", md.FullName())
			continue
		}
		if got := f.MapValue().Message().FullName(); got != fc.FullName() {
			t.Errorf("%s.facets values are %s, want %s", md.FullName(), got, fc.FullName())
		}
	}
}

// TestFacetCounts_WireBytesUnchanged pins the wire encoding of the facet
// counts: the move to the neutral proto keeps field numbers and types, so a
// client built against the old descriptor reads the new bytes unchanged.
func TestFacetCounts_WireBytesUnchanged(t *testing.T) {
	counts := &pb.FacetCounts{Counts: map[string]int32{"open": 3}}
	want := []byte{0x0a, 0x08, 0x0a, 0x04, 'o', 'p', 'e', 'n', 0x10, 0x03}
	got, err := proto.MarshalOptions{Deterministic: true}.Marshal(counts)
	if err != nil {
		t.Fatalf("marshal FacetCounts: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("FacetCounts bytes = % x, want % x", got, want)
	}

	resp := &pb.ListProjectsResponse{Facets: map[string]*pb.FacetCounts{"state": counts}}
	wantResp := append([]byte{0x3a, 0x13, 0x0a, 0x05, 's', 't', 'a', 't', 'e', 0x12, 0x0a}, want...)
	got, err = proto.MarshalOptions{Deterministic: true}.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal ListProjectsResponse: %v", err)
	}
	if !bytes.Equal(got, wantResp) {
		t.Fatalf("ListProjectsResponse bytes = % x, want % x", got, wantResp)
	}

	var back pb.ListProjectsResponse
	if err := proto.Unmarshal(wantResp, &back); err != nil {
		t.Fatalf("unmarshal ListProjectsResponse: %v", err)
	}
	if n := back.GetFacets()["state"].GetCounts()["open"]; n != 3 {
		t.Fatalf("decoded facets[state][open] = %d, want 3", n)
	}
}
