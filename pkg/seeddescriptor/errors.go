package seeddescriptor

import "strconv"

// SecretMaterialError is returned for a descriptor that holds a private key, or
// a field the schema does not have. The schema has no field for a private key,
// plain key material, a password or a token, so a field outside it is refused
// as if it carried one. The error names where, never the value.
type SecretMaterialError struct {
	// Field is where in the descriptor the material is.
	Field string
	// Reason says what was found there.
	Reason string
}

func (e *SecretMaterialError) Error() string {
	return "seed descriptor: " + strconv.Quote(e.Field) + " is refused: " + e.Reason
}

// InvalidError is returned for a descriptor that does not decode, or that
// declares an object the operation it feeds would refuse.
type InvalidError struct {
	// Field is where in the descriptor the fault is. Empty means the whole
	// document.
	Field string
	// Reason says what is wrong.
	Reason string
	// Cause is the underlying error, if any. It is not printed when it may
	// quote a value of the descriptor.
	Cause error
}

func (e *InvalidError) Error() string {
	msg := "seed descriptor: "
	if e.Field != "" {
		msg += strconv.Quote(e.Field) + ": "
	}
	return msg + e.Reason
}

// Unwrap exposes the underlying error.
func (e *InvalidError) Unwrap() error { return e.Cause }

// UnsignedError is returned for a descriptor that carries no signature.
type UnsignedError struct{}

func (e *UnsignedError) Error() string {
	return "seed descriptor: it is not signed"
}

// UntrustedSignerError is returned for a descriptor whose signature does not
// verify under the key the operator named at first boot.
type UntrustedSignerError struct {
	// KeyID is the key id the signature claims. It is a hint from the
	// unverified envelope and may be empty.
	KeyID string
}

func (e *UntrustedSignerError) Error() string {
	msg := "seed descriptor: its signature does not verify under the trusted signing key"
	if e.KeyID != "" {
		msg += " (it claims key " + strconv.Quote(e.KeyID) + ")"
	}
	return msg
}

// ConflictError is returned when an object the descriptor declares already
// exists with other content. The existing object is left as it is.
type ConflictError struct {
	// Kind is the object's kind: tenant, policy or key.
	Kind string
	// TenantID is the tenant that owns the object, or the tenant itself.
	TenantID string
	// Name is the object's name within the tenant. Empty for a tenant.
	Name string
}

func (e *ConflictError) Error() string {
	msg := "seed descriptor: " + e.Kind + " "
	if e.Name != "" {
		msg += strconv.Quote(e.Name) + " of tenant "
	}
	return msg + strconv.Quote(e.TenantID) + " already exists with other content"
}
