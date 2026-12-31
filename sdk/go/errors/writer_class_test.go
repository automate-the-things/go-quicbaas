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

package errors

import (
	"errors"
	"testing"
)

// The wire transports carry the refusal as a conflict whose message is the
// server's refusal text; AsWriterClassRefused decodes it, owner included.
func TestAsWriterClassRefused_DecodesTheConflict(t *testing.T) {
	wire := New(CodeConflict, "rest.parseErrorResponse",
		`ServicesService.undeploy: writer class: delete refused on service "acme/web": held by controller(service/web), writer api`)
	err := AsWriterClassRefused(wire)
	var refused *WriterClassRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("not typed: %v", err)
	}
	if !IsConflict(err) || !IsWriterClassRefused(err) {
		t.Fatalf("the refusal is a conflict and a writer-class refusal: %v", err)
	}
	if refused.WriteOp != "delete" || refused.Kind != "service" || refused.Name != "acme/web" {
		t.Fatalf("object: %+v", refused)
	}
	if want := (WriterClassRecord{Class: "controller", OwnerKind: "service", OwnerName: "web"}); refused.Held != want {
		t.Fatalf("held %+v, want %+v", refused.Held, want)
	}
	if refused.Writer != (WriterClassRecord{Class: "api"}) {
		t.Fatalf("writer %+v", refused.Writer)
	}
	if refused.Op != "rest.parseErrorResponse" {
		t.Fatalf("op %q", refused.Op)
	}
}

// gRPC and Unix carry the server's conflict as already-exists; the refusal
// text decodes to the same typed conflict.
func TestAsWriterClassRefused_DecodesAlreadyExists(t *testing.T) {
	wire := New(CodeAlreadyExists, "grpc.services.Stop",
		`ServicesService.undeploy: writer class: delete refused on service "acme/web": held by controller(service/web), writer api`)
	err := AsWriterClassRefused(wire)
	var refused *WriterClassRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("not typed: %v", err)
	}
	if !IsConflict(err) || !IsWriterClassRefused(err) {
		t.Fatalf("the refusal is a conflict and a writer-class refusal: %v", err)
	}
	if IsAlreadyExists(err) {
		t.Fatalf("the typed refusal is not an already-exists error: %v", err)
	}
	if refused.WriteOp != "delete" || refused.Kind != "service" || refused.Name != "acme/web" {
		t.Fatalf("object: %+v", refused)
	}
	if want := (WriterClassRecord{Class: "controller", OwnerKind: "service", OwnerName: "web"}); refused.Held != want {
		t.Fatalf("held %+v, want %+v", refused.Held, want)
	}
	if refused.Writer != (WriterClassRecord{Class: "api"}) {
		t.Fatalf("writer %+v", refused.Writer)
	}
	if refused.Op != "grpc.services.Stop" {
		t.Fatalf("op %q", refused.Op)
	}
}

func TestAsWriterClassRefused_LeavesOtherErrors(t *testing.T) {
	for name, err := range map[string]error{
		"nil":            nil,
		"another code":   New(CodeNotFound, "op", `writer class: delete refused: held by api, writer seed`),
		"plain conflict": New(CodeConflict, "op", "generation changed"),
		"bad record":     New(CodeConflict, "op", `writer class: delete refused: held by API!, writer seed`),

		"plain already exists":      New(CodeAlreadyExists, "op", "service exists"),
		"bad record already exists": New(CodeAlreadyExists, "op", `writer class: delete refused: held by API!, writer seed`),
	} {
		if got := AsWriterClassRefused(err); got != err {
			t.Errorf("%s: answered %v, want it unchanged", name, got)
		}
	}
	none := New(CodeConflict, "op", `writer class: update refused: held by none, writer api`)
	refused, ok := ParseWriterClassRefused("op", none.Error())
	if !ok || refused.Held != (WriterClassRecord{}) || refused.Name != "" {
		t.Fatalf("a refusal with no held record and no object: %+v %v", refused, ok)
	}
}
