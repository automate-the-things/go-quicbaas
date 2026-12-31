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

import "github.com/jeremyhahn/go-quicbaas/pkg/writerclass"

// The writer-class record every stored object carries, re-exported so
// clients and downstream hosts (go-trusted-platform's platform-writer-class)
// use the one type without importing go-quicbaas/pkg. An object has one
// manager; a write from another writer is refused with a
// *WriterRefusedError, which matches ErrWriterClassRefused.

// WriterClass names the kind of writer that manages a stored object.
type WriterClass = writerclass.Class

// The four writer classes.
const (
	WriterClassSeed       = writerclass.ClassSeed
	WriterClassAPI        = writerclass.ClassAPI
	WriterClassDescriptor = writerclass.ClassDescriptor
	WriterClassController = writerclass.ClassController
)

// WriterOwnerReference names the owner of an object a controller created.
type WriterOwnerReference = writerclass.OwnerReference

// WriterRecord is the writer-class record stored with an object.
type WriterRecord = writerclass.Record

// WriterOp is a class write: create, update, delete or prune.
type WriterOp = writerclass.Op

// The four class writes.
const (
	WriterOpCreate = writerclass.OpCreate
	WriterOpUpdate = writerclass.OpUpdate
	WriterOpDelete = writerclass.OpDelete
	WriterOpPrune  = writerclass.OpPrune
)

// WriterRefusedError is the typed refusal of a write from a writer that
// does not manage the object.
type WriterRefusedError = writerclass.RefusedError

// ErrWriterClassRefused is matched, under errors.Is, by every
// *WriterRefusedError.
var ErrWriterClassRefused = writerclass.ErrRefused
