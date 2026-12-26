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
	"regexp"
	"strconv"
	"strings"
)

// WriterClassRecord is a writer-class record as a refusal names it: the
// class and, for class controller, the owner's kind and name.
type WriterClassRecord struct {
	Class     string
	OwnerKind string
	OwnerName string
}

// String renders the record as the server does: class, or
// class(kind/name) with an owner; "none" for no record.
func (r WriterClassRecord) String() string {
	switch {
	case r == (WriterClassRecord{}):
		return "none"
	case r.OwnerKind == "" && r.OwnerName == "":
		return r.Class
	}
	return r.Class + "(" + r.OwnerKind + "/" + r.OwnerName + ")"
}

// WriterClassRefusedError is the refusal of a write from a writer class
// that does not manage the object: an update, delete or prune of an object
// another class (or another controller's owner) holds. The server answers
// it as a conflict, which gRPC and Unix carry as already-exists; the SDK
// decodes both to this type.
//
// It embeds a *QBError carrying CodeConflict, so IsConflict still
// classifies it, while IsWriterClassRefused identifies it precisely.
type WriterClassRefusedError struct {
	*QBError

	// WriteOp is the refused write: create, update, delete or prune.
	WriteOp string
	// Kind and Name name the object.
	Kind string
	Name string
	// Held is the record stored with the object; Writer the record of the
	// refused writer.
	Held   WriterClassRecord
	Writer WriterClassRecord
}

// NewWriterClassRefused constructs the refusal of writeOp on the object
// kind/name, held by held, from writer.
func NewWriterClassRefused(op, writeOp, kind, name string, held, writer WriterClassRecord) *WriterClassRefusedError {
	var b strings.Builder
	b.WriteString("writer class: " + writeOp + " refused")
	if kind != "" || name != "" {
		b.WriteString(" on " + kind + " " + strconv.Quote(name))
	}
	b.WriteString(": held by " + held.String() + ", writer " + writer.String())
	return &WriterClassRefusedError{
		QBError: New(CodeConflict, op, b.String()),
		WriteOp: writeOp, Kind: kind, Name: name, Held: held, Writer: writer,
	}
}

// Is reports whether target is a *WriterClassRefusedError, or matches the
// embedded *QBError's code.
func (e *WriterClassRefusedError) Is(target error) bool {
	if _, ok := target.(*WriterClassRefusedError); ok {
		return true
	}
	return e.QBError.Is(target)
}

// Unwrap exposes the embedded *QBError so the code predicates (IsConflict,
// Code) classify the refusal through errors.As.
func (e *WriterClassRefusedError) Unwrap() error { return e.QBError }

// IsWriterClassRefused reports whether err is, or wraps, a
// *WriterClassRefusedError.
func IsWriterClassRefused(err error) bool {
	var target *WriterClassRefusedError
	return errors.As(err, &target)
}

// writerClassRefusal matches the refusal text the server's writer-class
// check renders: writer class: <op> refused[ on <kind> "<name>"]: held by
// <record>, writer <record>.
var writerClassRefusal = regexp.MustCompile(
	`writer class: (create|update|delete|prune) refused(?: on (\S*) ("(?:[^"\\]|\\.)*"))?: held by (\S+), writer ([^\s:]+)`)

// writerClassRecordText matches one rendered record: class or
// class(kind/name).
var writerClassRecordText = regexp.MustCompile(`^([a-z]+)(?:\(([^/()]*)/([^()]*)\))?$`)

// AsWriterClassRefused answers err as a *WriterClassRefusedError when it is
// a conflict whose message carries the server's writer-class refusal, and
// err unchanged otherwise (nil included). gRPC and Unix answer the server's
// conflict as already-exists, so both codes are read. A transport calls it
// on the error a services verb answered.
func AsWriterClassRefused(err error) error {
	if err == nil || IsWriterClassRefused(err) || (!IsConflict(err) && !IsAlreadyExists(err)) {
		return err
	}
	refused, ok := ParseWriterClassRefused(Op(err), err.Error())
	if !ok {
		return err
	}
	return refused
}

// ParseWriterClassRefused decodes the refusal text in msg; ok is false when
// msg carries none or a record in it does not parse.
func ParseWriterClassRefused(op, msg string) (*WriterClassRefusedError, bool) {
	m := writerClassRefusal.FindStringSubmatch(msg)
	if m == nil {
		return nil, false
	}
	name := ""
	if m[3] != "" {
		unquoted, err := strconv.Unquote(m[3])
		if err != nil {
			return nil, false
		}
		name = unquoted
	}
	held, ok := parseWriterClassRecord(m[4])
	if !ok {
		return nil, false
	}
	writer, ok := parseWriterClassRecord(m[5])
	if !ok {
		return nil, false
	}
	return NewWriterClassRefused(op, m[1], m[2], name, held, writer), true
}

func parseWriterClassRecord(text string) (WriterClassRecord, bool) {
	if text == "none" {
		return WriterClassRecord{}, true
	}
	m := writerClassRecordText.FindStringSubmatch(text)
	if m == nil {
		return WriterClassRecord{}, false
	}
	return WriterClassRecord{Class: m[1], OwnerKind: m[2], OwnerName: m[3]}, true
}
