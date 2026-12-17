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

package quicbaas

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// TestWriterClassReexport pins the sdk/go names to the pkg/writerclass
// types, constants and errors they alias.
func TestWriterClassReexport(t *testing.T) {
	classes := map[WriterClass]writerclass.Class{
		WriterClassSeed:       writerclass.ClassSeed,
		WriterClassAPI:        writerclass.ClassAPI,
		WriterClassDescriptor: writerclass.ClassDescriptor,
		WriterClassController: writerclass.ClassController,
	}
	for got, want := range classes {
		if got != want {
			t.Fatalf("class %q, want %q", got, want)
		}
	}
	ops := map[WriterOp]writerclass.Op{
		WriterOpCreate: writerclass.OpCreate,
		WriterOpUpdate: writerclass.OpUpdate,
		WriterOpDelete: writerclass.OpDelete,
		WriterOpPrune:  writerclass.OpPrune,
	}
	for got, want := range ops {
		if got != want {
			t.Fatalf("op %q, want %q", got, want)
		}
	}

	// The aliases are the same types: a value of one is a value of the other.
	var rec writerclass.Record = WriterRecord{
		Class: WriterClassController,
		Owner: &WriterOwnerReference{Kind: "service", Name: "web"},
	}
	if err := rec.Validate(); err != nil {
		t.Fatalf("Validate = %v", err)
	}

	err := writerclass.Check(rec, WriterRecord{Class: WriterClassAPI}, WriterOpUpdate)
	var refused *WriterRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("Check = %v, want *WriterRefusedError", err)
	}
	if !errors.Is(err, ErrWriterClassRefused) {
		t.Fatal("errors.Is(refusal, ErrWriterClassRefused) = false")
	}
	if ErrWriterClassRefused != writerclass.ErrRefused {
		t.Fatal("ErrWriterClassRefused is not writerclass.ErrRefused")
	}
}
