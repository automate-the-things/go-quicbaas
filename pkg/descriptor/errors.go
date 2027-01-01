package descriptor

import (
	"errors"
	"fmt"
)

// Sentinel errors. Each typed error below unwraps to one of them.
var (
	// ErrUnregisteredKind is the class of UnregisteredKindError.
	ErrUnregisteredKind = errors.New("descriptor: unregistered kind")
	// ErrAPIVersion is returned for an apiVersion the registry does not serve.
	ErrAPIVersion = errors.New("descriptor: apiVersion not served")
	// ErrWriterClass is the class of WriterClassError.
	ErrWriterClass = errors.New("descriptor: object managed by another writer class")
	// ErrSignature is the class of SignatureError.
	ErrSignature = errors.New("descriptor: signature refused")
	// ErrTenant is returned when no tenant is given.
	ErrTenant = errors.New("descriptor: a tenant is required")
	// ErrNotFound is returned by a Store for an object it does not hold.
	ErrNotFound = errors.New("descriptor: object not found")
	// ErrStore wraps a Store failure.
	ErrStore = errors.New("descriptor: store failure")
	// ErrNotAtomic is returned when the tenant's store cannot commit a set
	// in one guarded batch. Nothing was stored, and the store never falls
	// back to single writes.
	ErrNotAtomic = fmt.Errorf("%w: the tenant's store cannot commit a guarded batch", ErrStore)
	// ErrRegistry is returned for a kind that cannot be registered.
	ErrRegistry = errors.New("descriptor: kind registration refused")
	// ErrOtherSet is the class of OtherSetError.
	ErrOtherSet = errors.New("descriptor: object declared by another descriptor set")
	// ErrDuplicate is returned for a set that declares one object twice.
	ErrDuplicate = errors.New("descriptor: object declared twice in the set")
)

// UnregisteredKindError refuses a document whose kind is neither built in
// nor registered. It names the kind.
type UnregisteredKindError struct {
	APIVersion string
	Kind       string
}

func (e *UnregisteredKindError) Error() string {
	return fmt.Sprintf("descriptor: kind %q (apiVersion %q) is not registered", e.Kind, e.APIVersion)
}

// Unwrap returns ErrUnregisteredKind and the InputValidationError of the
// `kind` field, so every transport maps it to its invalid-argument status.
func (e *UnregisteredKindError) Unwrap() []error {
	return []error{ErrUnregisteredKind, invalid("kind", "%q is not registered", e.Kind)}
}

// WriterClassError refuses a write or a delete of an object that another
// writer class manages.
type WriterClassError struct {
	Ref   Ref
	Class WriterClass // the class that manages the object
	By    WriterClass // the class that tried to change it
}

func (e *WriterClassError) Error() string {
	return fmt.Sprintf("descriptor: %s is managed by writer class %q; a %q write is refused", e.Ref, e.Class, e.By)
}

// Unwrap returns ErrWriterClass.
func (e *WriterClassError) Unwrap() error { return ErrWriterClass }

// OtherSetError refuses a document that names an object another descriptor
// set of the tenant declares.
type OtherSetError struct {
	Ref Ref
	Set string // the set that declares the object
	By  string // the set being applied
}

func (e *OtherSetError) Error() string {
	return fmt.Sprintf("descriptor: %s is declared by descriptor set %q; a write by set %q is refused", e.Ref, e.Set, e.By)
}

// Unwrap returns ErrOtherSet.
func (e *OtherSetError) Unwrap() error { return ErrOtherSet }

// SignatureError refuses a document whose envelope does not verify.
type SignatureError struct {
	KeyID  string
	Reason string
}

func (e *SignatureError) Error() string {
	if e.KeyID == "" {
		return "descriptor: signature refused: " + e.Reason
	}
	return fmt.Sprintf("descriptor: signature of key %q refused: %s", e.KeyID, e.Reason)
}

// Unwrap returns ErrSignature.
func (e *SignatureError) Unwrap() error { return ErrSignature }
