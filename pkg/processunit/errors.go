package processunit

import (
	"errors"
	"fmt"
)

var (
	// ErrInvalidTemplate reports a process template or policy that breaks a
	// rule of the process class.
	ErrInvalidTemplate = errors.New("processunit: invalid process unit")
	// ErrPolicyExceeded reports a template that asks for more than its
	// signed policy grants.
	ErrPolicyExceeded = errors.New("processunit: template asks for more than its policy grants")
	// ErrPolicyUnverified reports a policy whose signature was not verified.
	ErrPolicyUnverified = errors.New("processunit: policy signature not verified")
	// ErrBinaryMismatch reports a binary that does not match its digest.
	ErrBinaryMismatch = errors.New("processunit: binary does not match its digest")
)

// FieldError names the field of a template or policy that breaks a rule.
type FieldError struct {
	Field   string
	Message string
}

func (e *FieldError) Error() string {
	return fmt.Sprintf("processunit: %s: %s", e.Field, e.Message)
}

// Unwrap lets errors.Is match ErrInvalidTemplate.
func (e *FieldError) Unwrap() error { return ErrInvalidTemplate }

func fieldErr(field, format string, args ...any) error {
	return &FieldError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// PolicyExceededError names what a template asked for beyond its policy.
type PolicyExceededError struct {
	Field   string
	Asked   string
	Granted string
}

func (e *PolicyExceededError) Error() string {
	return fmt.Sprintf("processunit: %s: asked %q, policy grants %q", e.Field, e.Asked, e.Granted)
}

// Unwrap lets errors.Is match ErrPolicyExceeded.
func (e *PolicyExceededError) Unwrap() error { return ErrPolicyExceeded }

// BinaryMismatchError reports a binary whose content does not hash to the
// digest its template names.
type BinaryMismatchError struct {
	Path string
	Want string
	Got  string
}

func (e *BinaryMismatchError) Error() string {
	return fmt.Sprintf("processunit: binary %s: want %s, got %s", e.Path, e.Want, e.Got)
}

// Unwrap lets errors.Is match ErrBinaryMismatch.
func (e *BinaryMismatchError) Unwrap() error { return ErrBinaryMismatch }
