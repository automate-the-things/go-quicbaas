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

// Package descriptor re-exports the native descriptor's envelope and kind
// registry, so a client or a downstream host parses and validates a document
// exactly as the server does, without importing go-quicbaas/pkg. The schema is
// docs/native-descriptor/engineering.md.
package descriptor

import (
	"github.com/jeremyhahn/go-quicbaas/pkg/descriptor"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// APIVersion is the `apiVersion` of every built-in kind.
const APIVersion = descriptor.APIVersion

// DefaultNamespace is the namespace of a document that names none.
const DefaultNamespace = descriptor.DefaultNamespace

// The built-in kind names.
const (
	KindService  = descriptor.KindService
	KindJob      = descriptor.KindJob
	KindPolicy   = descriptor.KindPolicy
	KindVolume   = descriptor.KindVolume
	KindExposure = descriptor.KindExposure
)

type (
	// Document is a parsed descriptor.
	Document = descriptor.Document
	// Metadata is a document's `metadata`.
	Metadata = descriptor.Metadata
	// Ref names one object: its kind, name and namespace.
	Ref = descriptor.Ref
	// Kind serves one kind of descriptor, built-in or registered.
	Kind = descriptor.Kind
	// Registry is the set of kinds a parser accepts.
	Registry = descriptor.Registry
	// TypedKind is a Kind whose spec is the Go type T.
	TypedKind[T any] = descriptor.TypedKind[T]
	// UnregisteredKindError refuses a document and names its kind.
	UnregisteredKindError = descriptor.UnregisteredKindError
	// ValidationError refuses a document at the JSON path in its Field.
	ValidationError = orchestration.InputValidationError
)

// Errors matched under errors.Is.
var (
	ErrUnregisteredKind = descriptor.ErrUnregisteredKind
	ErrAPIVersion       = descriptor.ErrAPIVersion
	ErrRegistry         = descriptor.ErrRegistry
)

// NewRegistry returns a registry of the kinds given.
func NewRegistry(kinds ...Kind) (*Registry, error) { return descriptor.NewRegistry(kinds...) }
