package api

import (
	"errors"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

func TestNewWriterClassRefusedError_IsAConflictCarryingTheRefusal(t *testing.T) {
	refused := &writerclass.RefusedError{
		Op: writerclass.OpUpdate, Kind: "service", Name: "web",
		Held:   writerclass.Record{Class: writerclass.ClassDescriptor},
		Writer: writerclass.Record{Class: writerclass.ClassAPI},
	}
	err := NewWriterClassRefusedError("services.stop", refused)
	if err.Code != dberrors.ErrConflict || err.Op != "services.stop" {
		t.Fatalf("err = %+v, want an ErrConflict of services.stop", err)
	}
	var got *writerclass.RefusedError
	if !errors.As(err, &got) || got != refused || !errors.Is(err, writerclass.ErrRefused) {
		t.Fatalf("err = %v, want it to carry the refusal", err)
	}

	// A nil refusal still answers a conflict that is a refusal.
	if err := NewWriterClassRefusedError("services.stop", nil); err.Code != dberrors.ErrConflict || !errors.Is(err, writerclass.ErrRefused) {
		t.Fatalf("nil refusal = %v, want a conflict refusal", err)
	}
}
