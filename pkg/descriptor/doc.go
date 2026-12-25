// Package descriptor is the native descriptor engine of SPEC row
// native-descriptor (docs/native-descriptor/engineering.md): a tenant's
// signed descriptor set is verified, parsed through the kind registry,
// validated, stored as the tenant's desired state, compared with what is
// stored for a diff and pruned of what the set no longer declares.
//
// The kind set is a registry, never a closed list: a built-in kind and a
// registered kind take the same parse, apply, diff and prune path, and a
// document of an unregistered kind is refused with an
// UnregisteredKindError naming the kind.
//
// A descriptor is applied only as a signed document. The signature is a
// DSSE envelope whose payload type carries the signature scheme, so the
// scheme is an identified parameter inside what is signed; a verifier
// refuses a scheme outside the tenant's policy.
//
// An apply names a descriptor set and commits it in one go-qrdb transaction:
// the whole set changes or nothing does. Every stored object records its
// writer class and its set. Apply and prune change only objects of class
// descriptor in the set applied; a document naming an object of another
// class is refused with a WriterClassError, and one of another set with an
// OtherSetError. A pruned object is marked deleting and its record stays.
//
// The package links no Kubernetes code.
package descriptor
